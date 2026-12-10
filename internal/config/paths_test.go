package config

import (
	"path/filepath"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaultPaths(t *testing.T) {
	home := filepath.FromSlash("/home/u")
	j := func(parts ...string) string { return filepath.Join(parts...) }
	tests := []struct {
		name string
		goos string
		env  map[string]string
		want Paths
	}{
		{name: "linux defaults", goos: "linux", env: nil, want: Paths{
			Config: j(home, ".config", "yt2aorg"), Data: j(home, ".local", "share", "yt2aorg"),
			Work: j(home, ".cache", "yt2aorg", "work"), Bin: j(home, ".local", "share", "yt2aorg", "bin")}},
		{name: "linux xdg", goos: "linux", env: map[string]string{"XDG_CONFIG_HOME": "/x/c", "XDG_DATA_HOME": "/x/d", "XDG_CACHE_HOME": "/x/k"}, want: Paths{
			Config: j("/x/c", "yt2aorg"), Data: j("/x/d", "yt2aorg"), Work: j("/x/k", "yt2aorg", "work"), Bin: j("/x/d", "yt2aorg", "bin")}},
		{name: "freebsd like linux", goos: "freebsd", env: nil, want: Paths{
			Config: j(home, ".config", "yt2aorg"), Data: j(home, ".local", "share", "yt2aorg"),
			Work: j(home, ".cache", "yt2aorg", "work"), Bin: j(home, ".local", "share", "yt2aorg", "bin")}},
		{name: "macos", goos: "darwin", env: nil, want: Paths{
			Config: j(home, "Library", "Application Support", "yt2aorg"), Data: j(home, "Library", "Application Support", "yt2aorg"),
			Work: j(home, "Library", "Caches", "yt2aorg", "work"), Bin: j(home, "Library", "Application Support", "yt2aorg", "bin")}},
		{name: "windows", goos: "windows", env: map[string]string{"APPDATA": `C:\A`, "LOCALAPPDATA": `C:\L`}, want: Paths{
			Config: j(`C:\A`, "yt2aorg"), Data: j(`C:\L`, "yt2aorg"), Work: j(`C:\L`, "yt2aorg", "work"), Bin: j(`C:\L`, "yt2aorg", "bin")}},
		{name: "windows without env", goos: "windows", env: nil, want: Paths{
			Config: j(home, "AppData", "Roaming", "yt2aorg"), Data: j(home, "AppData", "Local", "yt2aorg"),
			Work: j(home, "AppData", "Local", "yt2aorg", "work"), Bin: j(home, "AppData", "Local", "yt2aorg", "bin")}},
		{name: "override", goos: "linux", env: map[string]string{"YT2AORG_HOME": "/srv/y"}, want: Paths{
			Config: "/srv/y", Data: "/srv/y", Work: j("/srv/y", "work"), Bin: j("/srv/y", "bin")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultPaths(tt.goos, envMap(tt.env), home)
			if got != tt.want {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestConfigFile(t *testing.T) {
	p := Paths{Config: filepath.FromSlash("/c")}
	if got := p.ConfigFile(); got != filepath.Join("/c", "config.yaml") {
		t.Errorf("ConfigFile() = %q", got)
	}
}
