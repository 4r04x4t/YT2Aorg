package ports

// WorkDirs makes the private directories in which videos are processed. A
// directory that its owner cannot remove, because the program is killed, must be
// recognizable as unused for a later run.
type WorkDirs interface {
	// Create makes a new empty directory in base, and base when it is missing. It
	// belongs to the caller until remove deletes it with everything in it.
	Create(base string) (dir string, remove func() error, err error)
}
