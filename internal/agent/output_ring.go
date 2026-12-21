package agent

import (
	"bytes"
	"fmt"
	"os"
	"sync"
)

const maxRunnerSpillBytes = 32 * 1024 * 1024 // 32 MiB ceiling for streamed spill files

// headTailCapture captures bounded command output while preserving BOTH the
// head (command start context) and the tail (compiler errors / test summaries)
// via a circular tail buffer, and optionally streaming the complete raw output
// to a unique 0600 spill file under spillDir when output exceeds capBytes.
type headTailCapture struct {
	mu             sync.Mutex
	capBytes       int
	headCap        int
	tailCap        int
	spillDir       string
	head           bytes.Buffer
	tail           []byte
	tailPos        int
	tailFull       bool
	truncated      bool
	totalBytes     int64
	spillFile      *os.File
	spillPath      string
	spillWritten   int64
	spillTruncated bool
	spillFailed    bool
}

func newHeadTailCapture(capBytes int, spillDir string) *headTailCapture {
	if capBytes <= 0 {
		capBytes = 256 * 1024
	}
	headCap := capBytes / 4
	if headCap < 1024 && capBytes >= 4096 {
		headCap = 1024
	}
	tailCap := capBytes - headCap
	if tailCap <= 0 {
		headCap = capBytes / 2
		tailCap = capBytes - headCap
	}
	return &headTailCapture{
		capBytes: capBytes,
		headCap:  headCap,
		tailCap:  tailCap,
		spillDir: spillDir,
	}
}

func (c *headTailCapture) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totalBytes += int64(len(p))

	if !c.truncated {
		if c.head.Len()+len(p) <= c.capBytes {
			c.head.Write(p)
			return
		}
		// First overflow: transition to head + circular tail buffer, and
		// lazily spill all bytes seen so far if spillDir is configured.
		c.truncated = true
		existing := c.head.Bytes()
		c.openSpillLocked(existing)
		c.writeSpillLocked(p)

		c.tail = make([]byte, c.tailCap)
		if len(existing) > c.headCap {
			overflow := append([]byte(nil), existing[c.headCap:]...)
			c.head.Truncate(c.headCap)
			c.writeTailLocked(overflow)
		}
		if c.head.Len() < c.headCap {
			need := min(c.headCap-c.head.Len(), len(p))
			c.head.Write(p[:need])
			p = p[need:]
		}
		c.writeTailLocked(p)
		return
	}

	c.writeSpillLocked(p)
	c.writeTailLocked(p)
}

func (c *headTailCapture) openSpillLocked(initial []byte) {
	if c.spillDir == "" || c.spillFile != nil || c.spillFailed {
		return
	}
	if err := os.MkdirAll(c.spillDir, 0700); err != nil {
		c.spillFailed = true
		return
	}
	// Use os.CreateTemp so spill filenames never collide across process restarts.
	f, err := os.CreateTemp(c.spillDir, "cmd-raw-*.txt")
	if err != nil {
		c.spillFailed = true
		return
	}
	_ = f.Chmod(0600)
	c.spillFile = f
	c.spillPath = f.Name()
	c.writeSpillLocked(initial)
}

func (c *headTailCapture) writeSpillLocked(p []byte) {
	if c.spillFile == nil || c.spillFailed || len(p) == 0 {
		return
	}
	rem := int64(maxRunnerSpillBytes) - c.spillWritten
	if rem <= 0 {
		c.spillTruncated = true
		return
	}
	chunk := p
	if int64(len(chunk)) > rem {
		chunk = chunk[:rem]
		c.spillTruncated = true
	}
	n, err := c.spillFile.Write(chunk)
	c.spillWritten += int64(n)
	if err != nil {
		c.spillFailed = true
		_ = c.spillFile.Close()
		c.spillFile = nil
		_ = os.Remove(c.spillPath)
		c.spillPath = ""
	}
}

func (c *headTailCapture) writeTailLocked(p []byte) {
	if len(p) == 0 || len(c.tail) == 0 {
		return
	}
	capN := len(c.tail)
	if len(p) >= capN {
		copy(c.tail, p[len(p)-capN:])
		c.tailPos = 0
		c.tailFull = true
		return
	}
	first := min(capN-c.tailPos, len(p))
	copy(c.tail[c.tailPos:], p[:first])
	c.tailPos += first
	if c.tailPos == capN {
		c.tailPos = 0
		c.tailFull = true
	}
	if rem := len(p) - first; rem > 0 {
		copy(c.tail[0:], p[first:])
		c.tailPos = rem
	}
}

func (c *headTailCapture) tailBytesLocked() []byte {
	if len(c.tail) == 0 {
		return nil
	}
	if !c.tailFull {
		out := make([]byte, c.tailPos)
		copy(out, c.tail[:c.tailPos])
		return out
	}
	out := make([]byte, len(c.tail))
	n := copy(out, c.tail[c.tailPos:])
	copy(out[n:], c.tail[:c.tailPos])
	return out
}

// Finish closes any open spill file and returns the decoded head+tail output
// alongside exact truncation accounting.
func (c *headTailCapture) Finish() (output string, truncated bool, totalBytes, omittedBytes int64, spillPath string, spillTruncated bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.spillFile != nil {
		_ = c.spillFile.Close()
		c.spillFile = nil
	}
	totalBytes = c.totalBytes
	spillPath = c.spillPath
	spillTruncated = c.spillTruncated
	if !c.truncated {
		return DecodeCommandOutput(c.head.Bytes()), false, totalBytes, 0, "", false
	}
	headBytes := TrimTruncatedUTF8Tail(c.head.Bytes())
	tailBytes := TrimTruncatedUTF8Head(c.tailBytesLocked())
	omittedBytes = totalBytes - int64(len(headBytes)) - int64(len(tailBytes))
	if omittedBytes < 0 {
		omittedBytes = 0
	}
	headStr := DecodeCommandOutput(headBytes)
	tailStr := DecodeCommandOutput(tailBytes)
	mid := fmt.Sprintf("\n... [%d bytes omitted from middle of %d total bytes; head+tail preserved] ...\n", omittedBytes, totalBytes)
	return headStr + mid + tailStr, true, totalBytes, omittedBytes, spillPath, spillTruncated
}
