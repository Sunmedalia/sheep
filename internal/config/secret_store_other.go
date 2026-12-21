//go:build !darwin && !linux && !windows

package config

import "fmt"

func checkKeychainAvailable() (bool, string) {
	return false, "keychain backend unsupported on this platform"
}

func newKeychainSecretStore(string) (SecretStore, error) {
	return nil, fmt.Errorf("keychain backend unsupported on this platform")
}
