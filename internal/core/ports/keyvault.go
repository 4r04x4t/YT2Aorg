package ports

import "context"

// KeyPlace tells where the archive.org keys are, never what they are.
type KeyPlace struct {
	// Present reports that there is a complete pair of keys.
	Present bool
	// Environment reports that they come from environment variables.
	Environment bool
	// Path is the file with the keys, or the one that Save would write.
	Path string
}

// KeyVault holds the archive.org keys. There is no way to read them.
type KeyVault interface {
	Place() KeyPlace
	// Check asks archive.org about keys that are not stored. The error wraps
	// domain.ErrArchiveKeys only when it rejects them; any other error means that
	// the question was not answered. No error contains a key.
	Check(ctx context.Context, access, secret string) error
	// Save stores the keys, makes sure that they are the ones that will be read
	// from now on, and puts them into use. It returns the path of the file also
	// with an error.
	Save(ctx context.Context, access, secret string) (path string, err error)
	// Reload puts the stored keys into use when they differ from the ones in use.
	Reload(ctx context.Context) (changed bool, err error)
}
