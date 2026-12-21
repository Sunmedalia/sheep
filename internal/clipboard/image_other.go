//go:build !windows

package clipboard

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"
)

const maxClipboardImageBytes = 10 * 1024 * 1024 // 10 MiB

// DetectImageMIME sniffs common image formats from leading magic bytes.
func DetectImageMIME(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

func runCommandOutputBounded(ctx context.Context, maxBytes int64, name string, args ...string) ([]byte, bool) {
	cmd := exec.CommandContext(ctx, name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	if int64(len(data)) > maxBytes {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, false
	}
	if err := cmd.Wait(); err != nil || readErr != nil {
		return nil, false
	}
	if len(data) == 0 {
		return nil, false
	}
	return data, true
}

func readFileBounded(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() <= 0 || st.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

// ReadImage reads an image payload from the system clipboard if one is present.
func ReadImage() ([]byte, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		if path, err := exec.LookPath("pngpaste"); err == nil {
			if out, ok := runCommandOutputBounded(ctx, maxClipboardImageBytes, path, "-"); ok {
				if mime := DetectImageMIME(out); mime != "" {
					return out, mime, true
				}
			}
		}
		tmpFile, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", false
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)

		script := `set outPath to (system attribute "DODO_CLIP_OUT")
set outFile to POSIX file outPath
try
	set imgData to the clipboard as «class PNGf»
	set fh to open for access outFile with write permission
	set eof fh to 0
	write imgData to fh
	close access fh
on error
	try
		close access outFile
	end try
	error "no image"
end try`
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		cmd.Env = append(os.Environ(), "DODO_CLIP_OUT="+tmpPath)
		if err := cmd.Run(); err != nil {
			return nil, "", false
		}
		data, ok := readFileBounded(tmpPath, maxClipboardImageBytes)
		if !ok {
			return nil, "", false
		}
		if mime := DetectImageMIME(data); mime != "" {
			return data, mime, true
		}
		return nil, "", false

	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if p, err := exec.LookPath("wl-paste"); err == nil {
				for _, mime := range []string{"image/png", "image/jpeg", "image/webp"} {
					if out, ok := runCommandOutputBounded(ctx, maxClipboardImageBytes, p, "--no-newline", "--type", mime); ok {
						if detected := DetectImageMIME(out); detected != "" {
							return out, detected, true
						}
					}
				}
			}
		}
		if os.Getenv("DISPLAY") != "" {
			if p, err := exec.LookPath("xclip"); err == nil {
				for _, mime := range []string{"image/png", "image/jpeg"} {
					if out, ok := runCommandOutputBounded(ctx, maxClipboardImageBytes, p, "-selection", "clipboard", "-t", mime, "-o"); ok {
						if detected := DetectImageMIME(out); detected != "" {
							return out, detected, true
						}
					}
				}
			}
		}
		return nil, "", false
	}
}
