package terminal

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

// ListeningPort describes a TCP socket in LISTEN state owned by a process
// inside a terminal pane's process tree.
type ListeningPort struct {
	Proto   string `json:"proto"` // "tcp" | "tcp6"
	Address string `json:"address"`
	Port    int    `json:"port"`
	PID     int    `json:"pid"`
	Process string `json:"process,omitempty"`
	URL     string `json:"url,omitempty"`
}

// ShellPID returns the underlying shell process PID when running locally, or 0.
func (s *Session) ShellPID() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// ListeningPortsForPIDTrees inspects only the process trees rooted at rootPIDs
// and returns TCP listening ports grouped by each root PID.
func ListeningPortsForPIDTrees(rootPIDs []int) map[int][]ListeningPort {
	uniq := make([]int, 0, len(rootPIDs))
	seen := make(map[int]bool, len(rootPIDs))
	for _, pid := range rootPIDs {
		if pid > 0 && !seen[pid] {
			seen[pid] = true
			uniq = append(uniq, pid)
		}
	}
	if len(uniq) == 0 {
		return nil
	}
	raw := listeningPortsForPIDTreesOS(uniq)
	for root, ports := range raw {
		raw[root] = normalizeListeningPorts(ports)
	}
	return raw
}

func normalizeListeningPorts(in []ListeningPort) []ListeningPort {
	if len(in) == 0 {
		return nil
	}
	type key struct {
		proto string
		addr  string
		port  int
		pid   int
	}
	seen := make(map[key]bool, len(in))
	out := make([]ListeningPort, 0, len(in))
	for _, p := range in {
		if p.Port <= 0 {
			continue
		}
		if p.Proto == "" {
			p.Proto = "tcp"
		}
		if p.URL == "" {
			p.URL = FormatPortURL(p.Address, p.Port)
		}
		k := key{proto: p.Proto, addr: p.Address, port: p.Port, pid: p.PID}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		if out[i].PID != out[j].PID {
			return out[i].PID < out[j].PID
		}
		return out[i].Address < out[j].Address
	})
	return out
}

// FormatPortURL builds a clickable localhost URL for common HTTP/dev ports.
func FormatPortURL(addr string, port int) string {
	if port <= 0 {
		return ""
	}
	// Skip common non-HTTP database/broker ports.
	switch port {
	case 22, 25, 53, 3306, 5432, 6379, 9092, 11211, 27017:
		return ""
	}
	scheme := "http"
	if port == 443 || port == 8443 {
		scheme = "https"
	}
	host := "localhost"
	cleanAddr := strings.TrimSpace(addr)
	if cleanAddr != "" && cleanAddr != "0.0.0.0" && cleanAddr != "::" && cleanAddr != "*" &&
		cleanAddr != "127.0.0.1" && cleanAddr != "::1" {
		if ip := net.ParseIP(cleanAddr); ip != nil && ip.To4() == nil {
			host = "[" + cleanAddr + "]"
		} else {
			host = cleanAddr
		}
	}
	if (scheme == "http" && port == 80) || (scheme == "https" && port == 443) {
		return fmt.Sprintf("%s://%s", scheme, host)
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

// expandPIDTrees builds pid -> list of owning rootPIDs from a parent map.
func expandPIDTrees(rootPIDs []int, childrenByPPID map[int][]int) map[int][]int {
	owners := make(map[int][]int)
	for _, root := range rootPIDs {
		visited := map[int]bool{root: true}
		queue := []int{root}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			owners[cur] = append(owners[cur], root)
			for _, child := range childrenByPPID[cur] {
				if child > 0 && !visited[child] {
					visited[child] = true
					queue = append(queue, child)
				}
			}
		}
	}
	return owners
}

// parseLsofListeningOutput parses `lsof -nP -a -p <csv> -iTCP -sTCP:LISTEN -F pcn`
// output into ListeningPort records.
func parseLsofListeningOutput(raw string) []ListeningPort {
	var out []ListeningPort
	curPID := 0
	curCmd := ""
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if len(line) < 2 {
			continue
		}
		tag := line[0]
		val := line[1:]
		switch tag {
		case 'p':
			if pid, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && pid > 0 {
				curPID = pid
				curCmd = ""
			}
		case 'c':
			curCmd = strings.TrimSpace(val)
		case 'n':
			if curPID <= 0 {
				continue
			}
			addr, port, proto, ok := parseLsofEndpoint(val)
			if !ok {
				continue
			}
			out = append(out, ListeningPort{
				Proto:   proto,
				Address: addr,
				Port:    port,
				PID:     curPID,
				Process: curCmd,
				URL:     FormatPortURL(addr, port),
			})
		}
	}
	return out
}

func parseLsofEndpoint(raw string) (addr string, port int, proto string, ok bool) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "->"); idx >= 0 {
		s = s[:idx]
	}
	lastColon := strings.LastIndexByte(s, ':')
	if lastColon < 0 || lastColon == len(s)-1 {
		return "", 0, "", false
	}
	portVal, err := strconv.Atoi(s[lastColon+1:])
	if err != nil || portVal <= 0 || portVal > 65535 {
		return "", 0, "", false
	}
	host := strings.TrimSpace(s[:lastColon])
	proto = "tcp"
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		proto = "tcp6"
	} else if strings.Contains(host, ":") {
		proto = "tcp6"
	}
	if host == "*" || host == "" {
		if proto == "tcp6" {
			host = "::"
		} else {
			host = "0.0.0.0"
		}
	}
	return host, portVal, proto, true
}
