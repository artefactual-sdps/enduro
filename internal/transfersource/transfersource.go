// Package transfersource uploads transfers to, and deletes them from, an
// Archivematica transfer source location.
//
// The location can be an SFTP server, a filesystem directory, or an object
// store. Locations are opened with the gocloud.dev/blob drivers, but SFTP and
// filesystem locations are then written natively, because the blob API escapes
// some characters in file names, reserves the ".attrs" file extension, and
// can't preserve modification times or empty directories. Any of those would
// change the contents of the transfer received by Archivematica.
package transfersource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	// Register the "sftp" URL scheme, which the bucket package doesn't include.
	_ "github.com/TuSKan/gocloud-ext/blob/sftpblob"
	"github.com/dolmen-go/contextio"
	"github.com/go-logr/logr"
	"go.artefactual.dev/tools/bucket"
	"gocloud.dev/blob"

	"github.com/artefactual-sdps/enduro/internal/sftp"
)

var (
	// ErrAuth is returned when the location rejects the configured
	// credentials, or the location's identity can't be verified. Retrying
	// won't help until the configuration is fixed.
	ErrAuth = errors.New("auth")

	// ErrNotConfigured is returned when there is no transfer source config.
	ErrNotConfigured = errors.New("transfer source: not configured")
)

// Location is an Archivematica transfer source location.
type Location interface {
	// Copy copies the file or directory at srcPath to the root of the
	// location and returns its full path in the location. All of the bytes
	// uploaded are also written to progress.
	Copy(ctx context.Context, srcPath string, progress io.Writer) (string, error)

	// Delete removes the named file or directory, and all of its contents, from
	// the root of the location.
	Delete(ctx context.Context, name string) error
}

// backend implements the storage operations needed by a location. Names are
// slash-separated paths relative to the root of the location.
type backend interface {
	Mkdir(name string) error
	Create(ctx context.Context, name string) (io.WriteCloser, error)
	Chtimes(name string, modTime time.Time) error
	// RemoveAll returns fs.ErrNotExist when name doesn't exist.
	RemoveAll(ctx context.Context, name string) error
	// FullPath returns the full path of name, for information only.
	FullPath(name string) string
	Close() error
}

type location struct {
	open func(context.Context) (backend, error)
}

var _ Location = (*location)(nil)

// New returns the location configured by cfg, or by the deprecated SFTP config
// when cfg is empty. The location is opened by each operation, so New doesn't
// check that it is accessible.
func New(logger logr.Logger, cfg Config, deprecated sftp.Config) (Location, error) {
	if cfg.IsEmpty() {
		if deprecated == (sftp.Config{}) {
			return nil, ErrNotConfigured
		}
		logger.Info("The [am.sftp] config is deprecated, use [am.transferSource] instead.")
		return &location{open: func(ctx context.Context) (backend, error) {
			return openDeprecatedSFTP(ctx, logger, deprecated)
		}}, nil
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if deprecated != (sftp.Config{}) {
		logger.Info("Ignoring the deprecated [am.sftp] config, because [am.transferSource] is set.")
	}

	return &location{open: func(ctx context.Context) (backend, error) {
		return openConfig(ctx, cfg)
	}}, nil
}

func openConfig(ctx context.Context, cfg Config) (backend, error) {
	if cfg.SFTP.Valid() {
		b, err := cfg.SFTP.OpenBucket(ctx)
		if err != nil {
			return nil, openError(err)
		}
		return newSFTPBackend(b, path.Join("/", cfg.SFTP.Directory))
	}

	var u url.URL
	if cfg.URL != "" {
		parsed, err := url.Parse(cfg.URL)
		if err != nil {
			return nil, errors.New("open transfer source: invalid url")
		}
		u = *parsed
	}

	b, err := bucket.NewWithConfig(ctx, &cfg.Config)
	if err != nil {
		// Don't expose a password in the URL.
		if _, ok := u.User.Password(); ok {
			msg := strings.ReplaceAll(err.Error(), cfg.URL, u.Redacted())
			err = errors.New(strings.ReplaceAll(msg, u.String(), u.Redacted()))
		}
		return nil, openError(err)
	}

	switch u.Scheme {
	case schemeSFTP:
		return newSFTPBackend(b, path.Join("/", u.Path))
	case schemeFile:
		// The bucket has checked, and optionally created, the directory.
		if err := b.Close(); err != nil {
			return nil, fmt.Errorf("open transfer source: %v", err)
		}
		dir := u.Path
		if u.Host == "." {
			dir = "." + dir
		}
		return newFileBackend(filepath.FromSlash(dir))
	default:
		return &objectBackend{bucket: b}, nil
	}
}

// openError wraps an error opening a location, and identifies authentication
// errors. The SFTP driver doesn't wrap its errors, so they can only be
// recognized by their message.
func openError(err error) error {
	for _, s := range []string{
		"unable to authenticate",
		"no authentication available",
		"private key",
		"private_key",
		"known_hosts",
		"knownhosts:",
	} {
		if strings.Contains(err.Error(), s) {
			return fmt.Errorf("open transfer source: %w: %v", ErrAuth, err)
		}
	}
	return fmt.Errorf("open transfer source: %w", err)
}

func (l *location) Copy(ctx context.Context, srcPath string, progress io.Writer) (string, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}

	b, err := l.open(ctx)
	if err != nil {
		return "", err
	}
	defer b.Close()

	// Close the connection when ctx is canceled, to interrupt any operation
	// that is waiting for the server.
	stop := context.AfterFunc(ctx, func() { _ = b.Close() })
	defer stop()

	name := filepath.Base(srcPath)
	if info.IsDir() {
		err = uploadDir(ctx, b, srcPath, name, progress)
	} else {
		err = uploadFile(ctx, b, srcPath, name, progress)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("upload %q: %w", name, err)
	}

	return b.FullPath(name), nil
}

func (l *location) Delete(ctx context.Context, name string) error {
	// Never delete the root of the location, or anything outside of it.
	if name == "." || !fs.ValidPath(name) {
		return fmt.Errorf("invalid path: %q", name)
	}

	b, err := l.open(ctx)
	if err != nil {
		return err
	}
	defer b.Close()

	stop := context.AfterFunc(ctx, func() { _ = b.Close() })
	defer stop()

	if err := b.RemoveAll(ctx, name); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("unable to remove %q: %w", name, err)
	}

	return nil
}

func uploadFile(ctx context.Context, b backend, srcPath, name string, progress io.Writer) error {
	f, err := os.Open(srcPath) // #nosec G304 -- The path is set by the workflow.
	if err != nil {
		return err
	}
	defer f.Close()

	return copyFile(ctx, b, f, name, progress)
}

func uploadDir(ctx context.Context, b backend, srcPath, name string, progress io.Writer) error {
	root, err := os.OpenRoot(srcPath)
	if err != nil {
		return err
	}
	defer root.Close()

	type dirModTime struct {
		name    string
		modTime time.Time
	}
	var dirs []dirModTime

	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		dest := path.Join(name, p)
		if d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			dirs = append(dirs, dirModTime{name: dest, modTime: info.ModTime()})
			return b.Mkdir(dest)
		}

		f, err := root.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()

		return copyFile(ctx, b, f, dest, progress)
	})
	if err != nil {
		return err
	}

	// Creating files and subdirectories updates the modification time of their
	// parent directory, so set directory times after everything is copied.
	for _, d := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.Chtimes(d.name, d.modTime); err != nil {
			return fmt.Errorf("preserve modification time: %q: %w", d.name, err)
		}
	}

	return nil
}

func copyFile(ctx context.Context, b backend, f *os.File, dest string, progress io.Writer) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}

	// Canceling the context stops an object store from saving a partial file
	// when the writer is closed.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	w, err := b.Create(ctx, dest)
	if err != nil {
		return fmt.Errorf("create %q: %w", dest, err)
	}

	_, copyErr := io.Copy(contextio.NewWriter(ctx, w), io.TeeReader(contextio.NewReader(ctx, f), progress))
	if copyErr != nil {
		cancel()
		_ = w.Close()
		return fmt.Errorf("copy %q: %w", dest, copyErr)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close %q: %w", dest, err)
	}

	if err := b.Chtimes(dest, info.ModTime()); err != nil {
		return fmt.Errorf("preserve modification time: %q: %w", dest, err)
	}

	return nil
}

// newBlobWriter returns a writer for an object. The content type is set because
// detecting it isn't useful to Archivematica.
func newBlobWriter(ctx context.Context, b *blob.Bucket, key string) (io.WriteCloser, error) {
	return b.NewWriter(ctx, key, &blob.WriterOptions{ContentType: "application/octet-stream"})
}
