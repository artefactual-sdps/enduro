package transfersource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/go-logr/logr"
	gosftp "github.com/pkg/sftp"
	"gocloud.dev/blob"

	"github.com/artefactual-sdps/enduro/internal/sftp"
)

// sftpBackend writes to a directory on an SFTP server.
type sftpBackend struct {
	client *gosftp.Client
	conn   io.Closer // Closes the client and its connection.
	root   string
}

// newSFTPBackend returns a backend that uses the connection opened by the SFTP
// blob driver. Closing the backend closes the bucket.
func newSFTPBackend(b *blob.Bucket, root string) (*sftpBackend, error) {
	var client *gosftp.Client
	if !b.As(&client) {
		_ = b.Close()
		return nil, errors.New("open transfer source: not an SFTP bucket")
	}
	return &sftpBackend{client: client, conn: b, root: root}, nil
}

// openDeprecatedSFTP opens a connection using the deprecated [am.sftp] config.
func openDeprecatedSFTP(ctx context.Context, logger logr.Logger, cfg sftp.Config) (*sftpBackend, error) {
	conn, err := sftp.Dial(ctx, logger, cfg)
	if err != nil {
		if _, ok := errors.AsType[*sftp.AuthError](err); ok {
			return nil, fmt.Errorf("open transfer source: %w: %v", ErrAuth, err)
		}
		return nil, fmt.Errorf("open transfer source: %w", err)
	}
	return &sftpBackend{client: conn.Client, conn: conn, root: cfg.RemoteDir}, nil
}

func (b *sftpBackend) Mkdir(name string) error {
	return b.client.MkdirAll(b.FullPath(name))
}

func (b *sftpBackend) Create(_ context.Context, name string) (io.WriteCloser, error) {
	// Note: Some SFTP servers don't support O_RDWR mode.
	return b.client.OpenFile(b.FullPath(name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}

func (b *sftpBackend) Chtimes(name string, modTime time.Time) error {
	return b.client.Chtimes(b.FullPath(name), modTime, modTime)
}

func (b *sftpBackend) RemoveAll(_ context.Context, name string) error {
	return b.client.RemoveAll(b.FullPath(name))
}

func (b *sftpBackend) FullPath(name string) string { return gosftp.Join(b.root, name) }

func (b *sftpBackend) Close() error { return b.conn.Close() }

// fileBackend writes to a filesystem directory.
type fileBackend struct {
	root *os.Root
}

func newFileBackend(dir string) (*fileBackend, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open transfer source: %w", err)
	}
	return &fileBackend{root: root}, nil
}

// Mkdir relies on the umask to restrict permissions, because Archivematica
// usually reads the transfer as a different user.
func (b *fileBackend) Mkdir(name string) error {
	return b.root.MkdirAll(filepath.FromSlash(name), 0o777)
}

// Create relies on the umask to restrict permissions, like Mkdir.
func (b *fileBackend) Create(_ context.Context, name string) (io.WriteCloser, error) {
	return b.root.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
}

func (b *fileBackend) Chtimes(name string, modTime time.Time) error {
	return b.root.Chtimes(filepath.FromSlash(name), modTime, modTime)
}

func (b *fileBackend) RemoveAll(_ context.Context, name string) error {
	name = filepath.FromSlash(name)
	if _, err := b.root.Lstat(name); err != nil {
		return err
	}
	return b.root.RemoveAll(name)
}

func (b *fileBackend) FullPath(name string) string {
	return filepath.Join(b.root.Name(), filepath.FromSlash(name))
}

func (b *fileBackend) Close() error { return b.root.Close() }

// objectBackend writes to an object store, which has no directories or
// modification times that can be set.
type objectBackend struct {
	bucket *blob.Bucket
}

func (b *objectBackend) Mkdir(string) error { return nil }

func (b *objectBackend) Create(ctx context.Context, name string) (io.WriteCloser, error) {
	return newBlobWriter(ctx, b.bucket, name)
}

func (b *objectBackend) Chtimes(string, time.Time) error { return nil }

func (b *objectBackend) RemoveAll(ctx context.Context, name string) error {
	exists, err := b.bucket.Exists(ctx, name)
	if err != nil {
		return err
	}

	// List every key before deleting, so that the pages don't change.
	var keys []string
	if exists {
		keys = append(keys, name)
	}
	iter := b.bucket.List(&blob.ListOptions{Prefix: name + "/"})
	for {
		obj, err := iter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		keys = append(keys, obj.Key)
	}
	if len(keys) == 0 {
		return fs.ErrNotExist
	}

	for _, key := range keys {
		if err := b.bucket.Delete(ctx, key); err != nil {
			return err
		}
	}

	return nil
}

func (b *objectBackend) FullPath(name string) string { return name }

func (b *objectBackend) Close() error { return b.bucket.Close() }
