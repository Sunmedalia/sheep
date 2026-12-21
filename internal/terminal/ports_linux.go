//go:build linux

package terminal

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type linuxListenSock struct {
	proto string
	addr  string
	port  int
}

func listeningPortsForPIDTreesOS(rootPIDs []int) map[int][]ListeningPort {
	childrenByPPID, commByPID := readLinuxProcessTree()
	pidOwners := expandPIDTrees(rootPIDs, childrenByPPID)
	if len(pidOwners) == 0 {
		return nil
	}

	inodes := make(map[string]linuxListenSock)
	parseProcNetTCP("/proc/net/tcp", "tcp", inodes)
	parseProcNetTCP("/proc/net/tcp6", "tcp6", inodes)
	if len(inodes) == 0 {
		return nil
	}

	res := make(map[int][]ListeningPort)
	for pid, roots := range pidOwners {
		fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		procName := commByPID[pid]
		for _, ent := range entries {
			link, err := os.Readlink(filepath.Join(fdDir, ent.Name()))
			if err != nil {
				continue
			}
			if !strings.HasPrefix(link, "socket:[") || !strings.HasSuffix(link, "]") {
				continue
			}
			inode := link[len("socket:[") : len(link)-1]
			sock, ok := inodes[inode]
			if !ok {
				continue
			}
			lp := ListeningPort{
				Proto:   sock.proto,
				Address: sock.addr,
				Port:    sock.port,
				PID:     pid,
				Process: procName,
				URL:     FormatPortURL(sock.addr, sock.port),
			}
			for _, r := range roots {
				res[r] = append(res[r], lp)
			}
		}
	}
	return res
}

func readLinuxProcessTree() (map[int][]int, map[int]string) {
	children := make(map[int][]int)
	comms := make(map[int]string)
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return children, comms
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(raw)
		lpar := strings.IndexByte(s, '(')
		rpar := strings.LastIndexByte(s, ')')
		if lpar < 0 || rpar <= lpar || rpar+2 >= len(s) {
			continue
		}
		comm := s[lpar+1 : rpar]
		fields := strings.Fields(s[rpar+2:])
		if len(fields) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid < 0 {
			continue
		}
		comms[pid] = comm
		if ppid > 0 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	return children, comms
}

func parseProcNetTCP(path, proto string, out map[string]linuxListenSock) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			continue
		}
		// st == "0A" means TCP_LISTEN.
		if !strings.EqualFold(fields[3], "0A") {
			continue
		}
		inode := fields[9]
		if inode == "" || inode == "0" {
			continue
		}
		addr, port, ok := parseProcHexAddrPort(fields[1], proto == "tcp6")
		if !ok {
			continue
		}
		out[inode] = linuxListenSock{proto: proto, addr: addr, port: port}
	}
}

func parseProcHexAddrPort(raw string, isV6 bool) (string, int, bool) {
	hexIP, hexPort, ok := strings.Cut(raw, ":")
	if !ok {
		return "", 0, false
	}
	port64, err := strconv.ParseUint(hexPort, 16, 16)
	if err != nil || port64 == 0 {
		return "", 0, false
	}
	b, err := hex.DecodeString(hexIP)
	if err != nil {
		return "", 0, false
	}
	if !isV6 && len(b) == 4 {
		ip := net.IPv4(b[3], b[2], b[1], b[0])
		return ip.String(), int(port64), true
	}
	if isV6 && len(b) == 16 {
		// Linux /proc/net/tcp6 stores four 32-bit little-endian words.
		ip := make(net.IP, 16)
		for w := 0; w < 4; w++ {
			ip[w*4+0] = b[w*4+3]
			ip[w*4+1] = b[w*4+2]
			ip[w*4+2] = b[w*4+1]
			ip[w*4+3] = b[w*4+0]
		}
		return ip.String(), int(port64), true
	}
	return "", 0, false
}
