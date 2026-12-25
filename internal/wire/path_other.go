//go:build !windows

package wire

// registeredFolders is empty: other systems have no list of folders besides the
// environment, and their package managers use folders that are always in it.
func registeredFolders() []string { return nil }
