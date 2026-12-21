package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

var (
	currentBinHashOnce sync.Once
	currentBinHashVal  string
)

// CurrentBinaryHash returns the first 16 hex characters of the running
// executable's SHA-256 digest (computed once per process). This reliably
// detects binary upgrades even when version/buildID strings did not change.
func CurrentBinaryHash() string {
	currentBinHashOnce.Do(func() {
		exe, err := os.Executable()
		if err != nil || exe == "" {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		currentBinHashVal = hex.EncodeToString(h.Sum(nil))[:16]
	})
	return currentBinHashVal
}

// CheckVersionUpgrade compares a running daemon's identity against the current
// CLI binary and returns a non-destructive migration hint when they differ.
func CheckVersionUpgrade(daemonVersion, daemonBuildID, daemonHash, clientVersion, clientBuildID, clientHash string) (mismatch bool, hint string) {
	dv := strings.TrimSpace(daemonVersion)
	cv := strings.TrimSpace(clientVersion)
	db := strings.TrimSpace(daemonBuildID)
	cb := strings.TrimSpace(clientBuildID)
	dh := strings.TrimSpace(daemonHash)
	ch := strings.TrimSpace(clientHash)

	if dv != "" && cv != "" && dv != cv {
		mismatch = true
	} else if db != "" && cb != "" && db != cb {
		mismatch = true
	} else if dh != "" && ch != "" && dh != ch {
		mismatch = true
	}
	if !mismatch {
		return false, ""
	}
	formatTag := func(ver, build, hash string) string {
		if ver == "" {
			ver = "unknown"
		}
		if build != "" && build != "dev" {
			return ver + "+" + build
		}
		if len(hash) >= 8 {
			return ver + "#" + hash[:8]
		}
		return ver
	}
	fromTag := formatTag(dv, db, dh)
	toTag := formatTag(cv, cb, ch)
	hint = fmt.Sprintf("Daemon is running an older binary (%s -> %s). Run 'dodo mux restart' to save session & migrate smoothly.", fromTag, toTag)
	return true, hint
}
