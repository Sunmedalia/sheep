//go:build darwin

package terminal

import (
	"slices"
	"testing"
)

func TestCollectDarwinListeningPortsPartialFallback(t *testing.T) {
	pidOwners := map[int][]int{
		100: {100}, // parent shell: syscall succeeds with 0 ports
		200: {100}, // child server: syscall fails (e.g. EPERM), must fall back to lsof
	}
	comms := map[int]string{
		100: "zsh",
		200: "node",
	}
	var fallbackCalledWith []int
	got := collectDarwinListeningPorts(
		pidOwners,
		comms,
		func(pid int, comm string) ([]ListeningPort, bool) {
			if pid == 100 {
				return nil, true
			}
			return nil, false
		},
		func(failedPIDs []int) []ListeningPort {
			fallbackCalledWith = append([]int(nil), failedPIDs...)
			return []ListeningPort{
				{PID: 200, Process: "node", Port: 3000, Address: "127.0.0.1", Proto: "tcp", URL: "http://localhost:3000"},
			}
		},
	)
	if !slices.Equal(fallbackCalledWith, []int{200}) {
		t.Fatalf("expected fallback only for failed PID [200], got %v", fallbackCalledWith)
	}
	ports := got[100]
	if len(ports) != 1 || ports[0].Port != 3000 || ports[0].PID != 200 {
		t.Fatalf("expected fallback port 3000 attributed to root 100, got %+v", ports)
	}
}
