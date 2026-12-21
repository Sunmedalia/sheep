//go:build windows

package clipboard

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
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

// ReadImage reads a bitmap image from the Windows clipboard via PowerShell (STA).
func ReadImage() ([]byte, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tmpFile, err := os.CreateTemp("", "dodo-clip-*.png")
	if err != nil {
		return nil, "", false
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	ps := `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$img = [System.Windows.Forms.Clipboard]::GetImage()
if ($img -eq $null) { exit 1 }
try {
	$img.Save($env:DODO_CLIP_OUT, [System.Drawing.Imaging.ImageFormat]::Png)
} finally {
	$img.Dispose()
}`
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", ps)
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
}
