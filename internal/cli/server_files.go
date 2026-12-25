package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// withInput opens the file at name for use; "-" is standard input and "" is nothing.
func withInput(name string, stdin io.Reader, use func(io.Reader) error) (err error) {
	switch name {
	case "":
		return use(nil)
	case "-":
		return use(stdin)
	}
	file, err := os.Open(name) // #nosec G304 -- the user names the file
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	return use(file)
}

// withOutput creates the private file at name for use, and removes it again after an
// error; "-" is standard output. An existing file is never replaced.
func withOutput(name string, stdout io.Writer, use func(io.Writer) error) error {
	if name == "-" {
		return use(stdout)
	}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the user names the file
	if err != nil {
		return fmt.Errorf("create the file: %w", err)
	}
	if err := errors.Join(use(file), file.Sync(), file.Close()); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}
