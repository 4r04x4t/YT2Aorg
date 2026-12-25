package wire

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// extendPath adds the folders that an installer has put into the PATH since this
// process was started. Windows tells them only to programs that start later, so
// without this the setup page would never find ffmpeg, and yt-dlp neither.
func (w *wiring) extendPath() error {
	folders := filepath.SplitList(os.Getenv("PATH"))
	before := len(folders)
	for _, folder := range w.host().NewFolders() {
		known := slices.ContainsFunc(folders, func(other string) bool {
			return strings.EqualFold(filepath.Clean(other), filepath.Clean(folder))
		})
		// A relative folder would mean another place for every program.
		if filepath.IsAbs(folder) && !known {
			folders = append(folders, folder)
		}
	}
	if len(folders) == before {
		return nil
	}
	return os.Setenv("PATH", strings.Join(folders, string(os.PathListSeparator)))
}
