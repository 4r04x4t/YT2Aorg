package wire

import (
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

// registeredFolders reads the PATH of the computer and of the user as a program
// that starts now would get it.
func registeredFolders() []string {
	var folders []string
	for _, place := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`},
		{registry.CURRENT_USER, "Environment"},
	} {
		key, err := registry.OpenKey(place.root, place.path, registry.QUERY_VALUE)
		if err != nil {
			continue // nobody has changed anything there
		}
		value, _, err := key.GetStringValue("Path")
		_ = key.Close()
		if err != nil {
			continue
		}
		if expanded, err := registry.ExpandString(value); err == nil {
			value = expanded
		}
		folders = append(folders, filepath.SplitList(value)...)
	}
	return folders
}
