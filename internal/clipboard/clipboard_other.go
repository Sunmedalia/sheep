//go:build !windows

package clipboard

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

type cmdCacheKey struct {
	path           string
	waylandDisplay string
	display        string
}

var (
	cmdCacheMu    sync.Mutex
	cmdCacheSet   bool
	cmdCacheEnv   cmdCacheKey
	cmdCacheRead  []string
	cmdCacheWrite []string
)

func commands() (read, write []string) {
	if runtime.GOOS == "darwin" {
		return []string{"pbpaste"}, []string{"pbcopy"}
	}
	key := cmdCacheKey{
		path:           os.Getenv("PATH"),
		waylandDisplay: os.Getenv("WAYLAND_DISPLAY"),
		display:        os.Getenv("DISPLAY"),
	}
	cmdCacheMu.Lock()
	if cmdCacheSet && cmdCacheEnv == key {
		r, w := cmdCacheRead, cmdCacheWrite
		cmdCacheMu.Unlock()
		return r, w
	}
	cmdCacheMu.Unlock()

	if key.waylandDisplay != "" {
		if _, e := exec.LookPath("wl-copy"); e == nil {
			read, write = []string{"wl-paste", "--no-newline"}, []string{"wl-copy"}
		}
	}
	if len(write) == 0 && key.display != "" {
		if _, e := exec.LookPath("xclip"); e == nil {
			read, write = []string{"xclip", "-selection", "clipboard", "-o"}, []string{"xclip", "-selection", "clipboard"}
		} else if _, e := exec.LookPath("xsel"); e == nil {
			read, write = []string{"xsel", "--clipboard", "--output"}, []string{"xsel", "--clipboard", "--input"}
		}
	}

	cmdCacheMu.Lock()
	cmdCacheEnv = key
	cmdCacheRead = read
	cmdCacheWrite = write
	cmdCacheSet = true
	cmdCacheMu.Unlock()
	return read, write
}

func platformClipboardAvailable() bool {
	_, write := commands()
	return len(write) > 0
}

func platformClipboardWrite(s string) bool {
	_, args := commands()
	if len(args) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run() == nil
}

func platformClipboardRead() (string, bool) {
	args, _ := commands()
	if len(args) == 0 {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	data, e := exec.CommandContext(ctx, args[0], args[1:]...).Output()
	if e != nil {
		return "", false
	}
	return string(data), true
}
