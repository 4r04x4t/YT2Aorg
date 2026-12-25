//go:build !unix

package wire

func directoryOwner(string) (owner, error) { return owner{}, errNoOwner }

func becomeUser(owner) error { return errNoOwner }
