package transfersource

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"go.artefactual.dev/tools/bucket"
	"gocloud.dev/blob/fileblob"
	"golang.org/x/crypto/ssh/knownhosts"
	"gotest.tools/v3/assert"
	tfs "gotest.tools/v3/fs"

	"github.com/artefactual-sdps/enduro/internal/sftp"
	"github.com/artefactual-sdps/enduro/internal/sftp/sftptest"
	"github.com/artefactual-sdps/enduro/internal/storage/types"
)

const (
	testUser     = "user"
	testPassword = "p@ss#1" // #nosec G101 -- Fake password.
)

// newLocations returns every type of location, each using a different empty
// directory, which is also returned. The object store is a file bucket, used
// only through the blob API.
func newLocations(t *testing.T) map[string]struct {
	loc Location
	dir string
} {
	t.Helper()

	hostKey, _ := sftptest.NewKey(t, "")
	key, keyPEM := sftptest.NewKey(t, "")
	addr := sftptest.StartServer(t, hostKey, testUser, testPassword, key.PublicKey())
	host, port, err := net.SplitHostPort(addr)
	assert.NilError(t, err)
	portNum, err := strconv.Atoi(port)
	assert.NilError(t, err)

	conf := tfs.NewDir(t, "enduro-transfersource-conf",
		tfs.WithFile("key", keyPEM, tfs.WithMode(0o600)),
		tfs.WithFile("known_hosts", knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n"),
	)

	dirs := map[string]string{}
	for _, name := range []string{"SFTP", "SFTP URL", "Deprecated SFTP", "Filesystem", "Object store"} {
		dirs[name] = t.TempDir()
	}

	sftpURL := url.URL{
		Scheme:   "sftp",
		User:     url.UserPassword(testUser, testPassword),
		Host:     addr,
		Path:     dirs["SFTP URL"],
		RawQuery: url.Values{"known_hosts_path": {conf.Join("known_hosts")}}.Encode(),
	}

	locs := map[string]struct {
		loc Location
		dir string
	}{}
	add := func(name string, cfg Config, deprecated sftp.Config) {
		loc, err := New(logr.Discard(), cfg, deprecated)
		assert.NilError(t, err)
		locs[name] = struct {
			loc Location
			dir string
		}{loc, dirs[name]}
	}
	add("SFTP", Config{SFTP: types.SFTPConfig{
		Address:        host,
		Port:           portNum,
		Username:       testUser,
		Directory:      dirs["SFTP"],
		PrivateKeyPath: conf.Join("key"),
		KnownHostsPath: conf.Join("known_hosts"),
	}}, sftp.Config{})
	add("SFTP URL", Config{URL: sftpURL.String()}, sftp.Config{})
	add("Deprecated SFTP", Config{}, sftp.Config{
		Host:           host,
		Port:           port,
		User:           testUser,
		RemoteDir:      dirs["Deprecated SFTP"],
		KnownHostsFile: conf.Join("known_hosts"),
		PrivateKey:     sftp.PrivateKey{Path: conf.Join("key")},
	})
	add("Filesystem", Config{URL: "file://" + dirs["Filesystem"]}, sftp.Config{})
	locs["Object store"] = struct {
		loc Location
		dir string
	}{
		loc: &location{open: func(context.Context) (backend, error) {
			b, err := fileblob.OpenBucket(dirs["Object store"], &fileblob.Options{
				Metadata:  fileblob.MetadataDontWrite,
				NoTempDir: true,
			})
			return &objectBackend{bucket: b}, err
		}},
		dir: dirs["Object store"],
	}

	return locs
}

func TestLocationUploadAndDelete(t *testing.T) {
	t.Parallel()

	const oddName = `a:b? "c" <d>|*\.txt`
	fileTime := time.Date(2001, time.February, 3, 4, 5, 6, 0, time.UTC)
	nestedTime := time.Date(2002, time.March, 4, 5, 6, 7, 0, time.UTC)
	rootTime := time.Date(2003, time.April, 5, 6, 7, 8, 0, time.UTC)

	src := tfs.NewDir(t, "enduro-transfersource-src",
		tfs.WithDir("transfer",
			tfs.WithFile("test.txt", "Testing 1-2-3"),
			tfs.WithDir("nested", tfs.WithFile(oddName, "odd")),
		),
	)
	transfer := src.Join("transfer")
	assert.NilError(t, os.Chtimes(filepath.Join(transfer, "test.txt"), fileTime, fileTime))
	assert.NilError(t, os.Chtimes(filepath.Join(transfer, "nested"), nestedTime, nestedTime))
	assert.NilError(t, os.Chtimes(transfer, rootTime, rootTime))

	for name, l := range newLocations(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// A sibling with the same name prefix must never be deleted.
			assert.NilError(t, os.WriteFile(filepath.Join(l.dir, "transfer2"), []byte("keep"), 0o600))

			var progress bytes.Buffer
			got, err := l.loc.Copy(t.Context(), transfer, &progress)
			assert.NilError(t, err)
			assert.Equal(t, progress.Len(), 16)

			dest := filepath.Join(l.dir, "transfer")
			if name == "Object store" {
				assert.Equal(t, got, "transfer")
			} else {
				assert.Equal(t, got, dest)
			}

			for p, want := range map[string]struct {
				content string
				modTime time.Time
			}{
				"test.txt":          {content: "Testing 1-2-3", modTime: fileTime},
				"nested/" + oddName: {content: "odd"},
				"nested":            {modTime: nestedTime},
				".":                 {modTime: rootTime},
			} {
				info, err := os.Stat(filepath.Join(dest, p))
				assert.NilError(t, err)
				if !info.IsDir() {
					b, err := os.ReadFile(filepath.Join(dest, p))
					assert.NilError(t, err)
					assert.Equal(t, string(b), want.content)
				}
				if name != "Object store" && !want.modTime.IsZero() {
					assert.Equal(t, info.ModTime().Unix(), want.modTime.Unix(), p)
				}
			}

			// Uploading again, as an activity retry does, replaces the files.
			_, err = l.loc.Copy(t.Context(), transfer, io.Discard)
			assert.NilError(t, err)

			assert.NilError(t, l.loc.Delete(t.Context(), "transfer"))
			if name == "Object store" {
				_, err = os.Stat(filepath.Join(dest, "test.txt"))
			} else {
				_, err = os.Stat(dest)
			}
			assert.ErrorIs(t, err, fs.ErrNotExist)
			_, err = os.Stat(filepath.Join(l.dir, "transfer2"))
			assert.NilError(t, err)

			// Upload and delete a single file.
			_, err = l.loc.Copy(t.Context(), filepath.Join(transfer, "test.txt"), io.Discard)
			assert.NilError(t, err)
			assert.NilError(t, l.loc.Delete(t.Context(), "test.txt"))

			assert.ErrorIs(t, l.loc.Delete(t.Context(), "missing"), fs.ErrNotExist)
			for _, bad := range []string{"", ".", "..", "../x", "/transfer2"} {
				assert.ErrorContains(t, l.loc.Delete(t.Context(), bad), "invalid path")
			}
		})
	}
}

// TestLocationKeepsFiles checks files that the blob API can't store.
func TestLocationKeepsFiles(t *testing.T) {
	t.Parallel()

	src := tfs.NewDir(t, "enduro-transfersource-src",
		tfs.WithDir("transfer", tfs.WithFile("data.attrs", "x"), tfs.WithDir("empty")),
	)

	for name, l := range newLocations(t) {
		if name == "Object store" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := l.loc.Copy(t.Context(), src.Join("transfer"), io.Discard)
			assert.NilError(t, err)
			assert.Assert(t, tfs.Equal(l.dir, tfs.Expected(t,
				tfs.MatchAnyFileMode,
				tfs.WithDir("transfer", tfs.MatchAnyFileMode,
					tfs.WithFile("data.attrs", "x", tfs.MatchAnyFileMode),
					tfs.WithDir("empty", tfs.MatchAnyFileMode),
				),
			)))
		})
	}
}

func TestLocationCanceled(t *testing.T) {
	t.Parallel()

	src := tfs.NewDir(t, "enduro-transfersource-src",
		tfs.WithFile("one.txt", "1"), tfs.WithFile("two.txt", "2"),
	)

	for name, l := range newLocations(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Cancel the upload while the first file is copied.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err := l.loc.Copy(ctx, src.Path(), writerFunc(func(p []byte) (int, error) {
				cancel()
				return len(p), nil
			}))
			assert.ErrorIs(t, err, context.Canceled)
			_, err = os.Stat(filepath.Join(l.dir, filepath.Base(src.Path()), "two.txt"))
			assert.ErrorIs(t, err, fs.ErrNotExist)
		})
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestLocationOpenErrors(t *testing.T) {
	t.Parallel()

	hostKey, _ := sftptest.NewKey(t, "")
	otherKey, _ := sftptest.NewKey(t, "")
	addr := sftptest.StartServer(t, hostKey, testUser, testPassword)
	conf := tfs.NewDir(t, "enduro-transfersource-conf",
		tfs.WithFile("known_hosts", knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n"),
		tfs.WithFile("bad_known_hosts", knownhosts.Line([]string{addr}, otherKey.PublicKey())+"\n"),
		tfs.WithFile("empty", ""),
	)
	sftpConfig := func(password, dir, knownHosts string) Config {
		return Config{SFTP: types.SFTPConfig{
			Address:        addr,
			Username:       testUser,
			Password:       password,
			Directory:      dir,
			KnownHostsPath: conf.Join(knownHosts),
		}}
	}

	for name, tt := range map[string]struct {
		cfg      Config
		wantErr  string
		wantAuth bool
	}{
		"Wrong password": {
			cfg:      sftpConfig("wrong", conf.Path(), "known_hosts"),
			wantErr:  "unable to authenticate",
			wantAuth: true,
		},
		"Wrong host key": {
			cfg:      sftpConfig(testPassword, conf.Path(), "bad_known_hosts"),
			wantErr:  "key mismatch",
			wantAuth: true,
		},
		"Unknown host key": {
			cfg:      sftpConfig(testPassword, conf.Path(), "empty"),
			wantErr:  "key is unknown",
			wantAuth: true,
		},
		"Missing known hosts": {
			cfg:      sftpConfig(testPassword, conf.Path(), "missing"),
			wantErr:  "known_hosts",
			wantAuth: true,
		},
		"Missing SFTP directory": {
			cfg:     sftpConfig(testPassword, conf.Join("missing"), "known_hosts"),
			wantErr: "file does not exist",
		},
		"Missing filesystem directory": {
			cfg:     Config{Config: bucket.Config{URL: "file://" + conf.Join("missing")}},
			wantErr: "no such file or directory",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			loc, err := New(logr.Discard(), tt.cfg, sftp.Config{})
			assert.NilError(t, err)

			_, err = loc.Copy(t.Context(), conf.Join("empty"), io.Discard)
			assert.ErrorContains(t, err, tt.wantErr)
			if tt.wantAuth {
				assert.ErrorIs(t, err, ErrAuth)
			}
		})
	}

	t.Run("Hides the password in a URL", func(t *testing.T) {
		t.Parallel()

		u := url.URL{
			Scheme:   "sftp",
			User:     url.UserPassword(testUser, testPassword),
			Host:     addr,
			RawQuery: "unknown_param=1",
		}
		loc, err := New(logr.Discard(), Config{URL: u.String()}, sftp.Config{})
		assert.NilError(t, err)

		err = loc.Delete(t.Context(), "transfer")
		assert.ErrorContains(t, err, "unknown_param")
		assert.Assert(t, !strings.Contains(err.Error(), testPassword), err)
		assert.Assert(t, !strings.Contains(err.Error(), u.User.String()), err)
	})
}

func TestNew(t *testing.T) {
	t.Parallel()

	_, err := New(logr.Discard(), Config{}, sftp.Config{})
	assert.ErrorIs(t, err, ErrNotConfigured)

	sftpConfig := types.SFTPConfig{Address: "sftp.example.com", Username: "user"}
	for name, tt := range map[string]struct {
		cfg     Config
		wantErr string
	}{
		"Accepts SFTP":     {cfg: Config{SFTP: sftpConfig}},
		"Accepts a bucket": {cfg: Config{Config: bucket.Config{Bucket: "transfers", Region: "us-east-1"}}},
		"Accepts a prefix in an object store URL": {
			cfg: Config{Config: bucket.Config{URL: "s3://transfers?prefix=enduro/"}},
		},
		"Rejects more than one location": {
			cfg:     Config{Config: bucket.Config{URL: "file:///transfers"}, SFTP: sftpConfig},
			wantErr: "only one of url, bucket, or sftp can be set",
		},
		"Rejects incomplete SFTP": {
			cfg:     Config{SFTP: types.SFTPConfig{Address: "sftp.example.com"}},
			wantErr: "address and username are required",
		},
		"Rejects a prefix in a file URL": {
			cfg:     Config{Config: bucket.Config{URL: "file:///transfers?prefix=enduro/"}},
			wantErr: `"prefix" is not supported in a file url`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := New(logr.Discard(), tt.cfg, sftp.Config{})
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			assert.NilError(t, err)
		})
	}
}
