//go:build !darwin

package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
)

func setDockBadge(_ int) {}

func setNativeAppearance(_ bool) {}

func revealInFinder(path string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer", "/select,"+filepath.Clean(path)).Start()
	default:
		return exec.Command("xdg-open", filepath.Dir(path)).Start()
	}
}
