package wire

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// queueFile is the usual name of a job list, and queueLog what SQLite keeps beside it.
const (
	queueFile = "jobs.sqlite"
	queueLog  = queueFile + "-wal"
)

var errNoQueueFile = errors.New("there is no " + queueFile + " in it")

// TakeOver implements cli.ServerCare. The other job list is copied first and never
// opened in its place, so the old server stays as it is.
func (c serverCare) TakeOver(
	ctx context.Context, cfg config.Config, paths config.Paths, source string, in io.Reader,
) (taken cli.TakenOver, err error) {
	dir, err := os.MkdirTemp("", "yt2aorg-take-over-")
	if err != nil {
		return taken, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	own, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return taken, err
	}
	if err := fetchQueue(source, own, in, dir); err != nil {
		return taken, fmt.Errorf("take over %s: %w", source, err)
	}
	copied := filepath.Join(dir, queueFile)
	other, err := sqlstore.Open(ctx, copied) // this also brings it to the format of now
	if err != nil {
		return taken, fmt.Errorf("take over %s: %w", source, err)
	}
	defer func() { err = errors.Join(err, other.Close()) }()
	if taken.From, err = sqlstore.Overview(ctx, copied, c.w.now()); err != nil {
		return taken, err
	}
	taken.Whole, taken.Uploads, err = c.w.adopt(ctx, cfg, paths, copied, other)
	return taken, err
}

// fetchQueue copies the job list that source holds into dir.
func fetchQueue(source, own string, in io.Reader, dir string) error {
	if source == "-" {
		return unpackQueue(in, dir)
	}
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	file := source
	if info.IsDir() {
		file = filepath.Join(source, queueFile)
	}
	if mine, err := os.Stat(own); err == nil {
		if theirs, err := os.Stat(file); err == nil && os.SameFile(mine, theirs) {
			return errors.New("this is the job list of this server itself")
		}
	}
	if !info.IsDir() {
		archive, err := isArchive(file)
		if err != nil {
			return err
		}
		if archive {
			return copyFrom(file, func(in io.Reader) error { return unpackQueue(in, dir) })
		}
	}
	into := func(name string) func(io.Reader) error {
		return func(in io.Reader) error { return writeNew(filepath.Join(dir, name), in) }
	}
	if err := copyFrom(file, into(queueFile)); err != nil {
		return err
	}
	// The newest changes of a server that was killed are only in the log.
	if err := copyFrom(file+"-wal", into(queueLog)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

const sqliteMagic = "SQLite format 3\x00"

// isArchive reports a file that is no database itself.
func isArchive(name string) (archive bool, err error) {
	err = copyFrom(name, func(in io.Reader) error {
		start := make([]byte, len(sqliteMagic))
		n, err := io.ReadFull(in, start)
		archive = n > 0 && string(start) != sqliteMagic
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		return err
	})
	return archive, err
}

func copyFrom(name string, use func(io.Reader) error) (err error) {
	file, err := os.Open(name) // #nosec G304 -- the administrator names the old server
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.Join(fmt.Errorf("%s is not a regular file", name), err)
	}
	return use(file)
}

func writeNew(name string, in io.Reader) error {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- in a folder of this run
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("it holds %s more than once, so nobody can tell which one is meant; unpack it and name the folder", filepath.Base(name))
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(file, in)
	return errors.Join(err, file.Close())
}

// unpackQueue takes the job list out of a tar or tar.gz file, or out of nothing else: a
// name in the file never decides where something is written.
func unpackQueue(in io.Reader, dir string) error {
	buffered := bufio.NewReader(in)
	start, _ := buffered.Peek(len(sqliteMagic))
	if string(start) == sqliteMagic {
		return writeNew(filepath.Join(dir, queueFile), buffered)
	}
	in = buffered
	if bytes.HasPrefix(start, []byte{0x1f, 0x8b}) {
		unpacked, err := gzip.NewReader(buffered)
		if err != nil {
			return err
		}
		in = unpacked
	}
	found := false
	for archive := tar.NewReader(in); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("it is neither a job list nor a tar file: %w", err)
		}
		name := path.Base(header.Name)
		if header.Typeflag != tar.TypeReg || name != queueFile && name != queueLog {
			continue
		}
		if err := writeNew(filepath.Join(dir, name), archive); err != nil {
			return err
		}
		found = found || name == queueFile
	}
	if !found {
		return errNoQueueFile
	}
	return nil
}
