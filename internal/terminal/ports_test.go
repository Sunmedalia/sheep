package terminal

import (
	"net"
	"os"
	"testing"
)

func TestFormatPortURL(t *testing.T) {
	if got := FormatPortURL("127.0.0.1", 3000); got != "http://localhost:3000" {
		t.Fatalf("FormatPortURL(127.0.0.1, 3000) = %q", got)
	}
	if got := FormatPortURL("0.0.0.0", 80); got != "http://localhost" {
		t.Fatalf("FormatPortURL(0.0.0.0, 80) = %q", got)
	}
	if got := FormatPortURL("::1", 8443); got != "https://localhost:8443" {
		t.Fatalf("FormatPortURL(::1, 8443) = %q", got)
	}
	if got := FormatPortURL("127.0.0.1", 5432); got != "" {
		t.Fatalf("expected empty URL for postgres port 5432, got %q", got)
	}
	if got := FormatPortURL("127.0.0.1", 6379); got != "" {
		t.Fatalf("expected empty URL for redis port 6379, got %q", got)
	}
}

func TestParseLsofListeningOutput(t *testing.T) {
	raw := "p1234\ncnode\nn*:5173\nn[::1]:3000\np5678\ncpostgres\nn127.0.0.1:5432\n"
	got := parseLsofListeningOutput(raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 parsed ports, got %+v", got)
	}
	if got[0].PID != 1234 || got[0].Process != "node" || got[0].Port != 5173 || got[0].Address != "0.0.0.0" || got[0].URL != "http://localhost:5173" {
		t.Fatalf("unexpected port[0]: %+v", got[0])
	}
	if got[1].Proto != "tcp6" || got[1].Address != "::1" || got[1].Port != 3000 {
		t.Fatalf("unexpected port[1]: %+v", got[1])
	}
	if got[2].PID != 5678 || got[2].Port != 5432 || got[2].URL != "" {
		t.Fatalf("unexpected port[2]: %+v", got[2])
	}
}

func TestListeningPortsForCurrentProcessTree(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("unable to bind localhost listener in current environment: %v", err)
	}
	defer ln.Close()
	wantPort := ln.Addr().(*net.TCPAddr).Port
	pid := os.Getpid()

	byRoot := ListeningPortsForPIDTrees([]int{pid})
	ports := byRoot[pid]
	found := false
	for _, p := range ports {
		if p.Port == wantPort && p.PID == pid {
			found = true
			if p.URL == "" {
				t.Fatalf("expected localhost URL for ephemeral port %d, got %+v", wantPort, p)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected port %d for pid %d in %+v", wantPort, pid, ports)
	}
}
