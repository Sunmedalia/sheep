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
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", "/select,"+filepath.Clean(path))
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(path))
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
