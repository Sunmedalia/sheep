//go:build windows

package terminal

import (
	"encoding/binary"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

const (
	winAFInet               = 2
	winAFInet6              = 23
	winTCPTableOwnerPIDList = 3 // TCP_TABLE_OWNER_PID_LISTENER
	winErrorInsufficientBuf = 122
)

func listeningPortsForPIDTreesOS(rootPIDs []int) map[int][]ListeningPort {
	childrenByPPID, commByPID := readWindowsProcessTree()
	pidOwners := expandPIDTrees(rootPIDs, childrenByPPID)
	if len(pidOwners) == 0 {
		return nil
	}

	res := make(map[int][]ListeningPort)
	collectWindowsTCPListeners(winAFInet, "tcp", pidOwners, commByPID, res)
	collectWindowsTCPListeners(winAFInet6, "tcp6", pidOwners, commByPID, res)
	return res
}

func readWindowsProcessTree() (map[int][]int, map[int]string) {
	children := make(map[int][]int)
	comms := make(map[int]string)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return children, comms
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return children, comms
	}
	for {
		pid := int(entry.ProcessID)
		ppid := int(entry.ParentProcessID)
		if pid > 0 {
			comms[pid] = windows.UTF16ToString(entry.ExeFile[:])
			if ppid > 0 {
				children[ppid] = append(children[ppid], pid)
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return children, comms
}

func collectWindowsTCPListeners(family uint32, proto string, pidOwners map[int][]int, comms map[int]string, out map[int][]ListeningPort) {
	var size uint32
	r1, _, _ := procGetExtendedTcpTable.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		winTCPTableOwnerPIDList,
		0,
	)
	if r1 != winErrorInsufficientBuf || size < 4 {
		return
	}
	buf := make([]byte, size)
	r2, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		winTCPTableOwnerPIDList,
		0,
	)
	if r2 != 0 || len(buf) < 4 {
		return
	}
	numEntries := int(binary.LittleEndian.Uint32(buf[:4]))
	off := 4
	if family == winAFInet {
		// MIB_TCPROW_OWNER_PID: 24 bytes (state, localAddr, localPort, remoteAddr, remotePort, pid)
		const rowSize = 24
		for i := 0; i < numEntries && off+rowSize <= len(buf); i++ {
			ip := net.IPv4(buf[off+4], buf[off+5], buf[off+6], buf[off+7])
			port := int(binary.BigEndian.Uint16(buf[off+8 : off+10]))
			pid := int(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
			off += rowSize
			roots := pidOwners[pid]
			if len(roots) == 0 || port <= 0 {
				continue
			}
			lp := ListeningPort{
				Proto:   proto,
				Address: ip.String(),
				Port:    port,
				PID:     pid,
				Process: comms[pid],
				URL:     FormatPortURL(ip.String(), port),
			}
			for _, r := range roots {
				out[r] = append(out[r], lp)
			}
		}
		return
	}
	// MIB_TCP6ROW_OWNER_PID: 56 bytes (localAddr[16], localScopeId[4], localPort[4], remoteAddr[16], remoteScopeId[4], remotePort[4], state[4], pid[4])
	const rowSize6 = 56
	for i := 0; i < numEntries && off+rowSize6 <= len(buf); i++ {
		ip := net.IP(append([]byte(nil), buf[off:off+16]...))
		port := int(binary.BigEndian.Uint16(buf[off+20 : off+22]))
		pid := int(binary.LittleEndian.Uint32(buf[off+52 : off+56]))
		off += rowSize6
		roots := pidOwners[pid]
		if len(roots) == 0 || port <= 0 {
			continue
		}
		lp := ListeningPort{
			Proto:   proto,
			Address: ip.String(),
			Port:    port,
			PID:     pid,
			Process: comms[pid],
			URL:     FormatPortURL(ip.String(), port),
		}
		for _, r := range roots {
			out[r] = append(out[r], lp)
		}
	}
}
