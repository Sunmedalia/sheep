//go:build !windows && !linux

package tools

func RegisterWindowsTools(*Registry) {}
func RegisterLinuxTools(*Registry)   {}
