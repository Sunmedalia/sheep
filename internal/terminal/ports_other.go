//go:build !linux && !darwin && !windows

package terminal

func listeningPortsForPIDTreesOS(_ []int) map[int][]ListeningPort {
	return nil
}
