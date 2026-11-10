package types_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gliderlabs/ssh"
	"github.com/pkg/sftp"
	_ "gocloud.dev/blob/memblob"
	"gocloud.dev/gcerrors"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"gotest.tools/v3/assert"
	tfs "gotest.tools/v3/fs"

	"github.com/artefactual-sdps/enduro/internal/storage/types"
)

func TestLocationConfigEncoding(t *testing.T) {
	t.Parallel()

	type test struct {
		config      types.LocationConfig
		want        string
		wantErr     string
		wantInvalid bool
	}
	for name, tt := range map[string]test{
		"Encodes valid S3 config": {
			config: types.LocationConfig{
				Value: &types.S3Config{
					Bucket: "perma-aips-1",
					Region: "eu-west-1",
				},
			},
			want: `{"s3":{"bucket":"perma-aips-1","region":"eu-west-1"}}`,
		},
		"Encodes valid SFTP config": {
			config: types.LocationConfig{
				Value: &types.SFTPConfig{
					Address:   "sftp:22",
					Username:  "user",
					Password:  "secret",
					Directory: "upload",
				},
			},
			want: `{"sftp":{"address":"sftp:22","username":"user","password":"secret","directory":"upload"}}`,
		},
		"Encodes valid SFTP config without a password": {
			config: types.LocationConfig{
				Value: &types.SFTPConfig{
					Address:        "sftp.example.com",
					Port:           2222,
					Username:       "user",
					Directory:      "upload",
					PrivateKeyPath: "/keys/id_ed25519",
					KnownHostsPath: "/keys/known_hosts",
				},
			},
			want: `{"sftp":{"address":"sftp.example.com","port":2222,"username":"user","directory":"upload","private_key_path":"/keys/id_ed25519","known_hosts_path":"/keys/known_hosts"}}`,
		},
		"Encodes valid SFTP config with a private key env var": {
			config: types.LocationConfig{
				// #nosec G101 -- Fake env var names.
				Value: &types.SFTPConfig{
					Address:                 "sftp.example.com",
					Username:                "user",
					Directory:               "upload",
					PrivateKeyEnv:           "SFTP_KEY",
					PrivateKeyPassphraseEnv: "SFTP_KEY_PASS",
				},
			},
			want: `{"sftp":{"address":"sftp.example.com","username":"user","directory":"upload","private_key_env":"SFTP_KEY","private_key_passphrase_env":"SFTP_KEY_PASS"}}`,
		},
		"Encodes valid URL config": {
			config: types.LocationConfig{
				Value: &types.URLConfig{
					URL: "mem://",
				},
			},
			want: `{"url":{"url":"mem://"}}`,
		},
		"Encodes valid AMSS config": {
			config: types.LocationConfig{
				Value: &types.AMSSConfig{
					URL:      "http://127.0.0.1:62081",
					Username: "test",
					APIKey:   "secret",
				},
			},
			want: `{"amss":{"url":"http://127.0.0.1:62081","username":"test","api_key":"secret"}}`,
		},
		"Rejects invalid S3 config": {
			config: types.LocationConfig{
				Value: &types.S3Config{
					Bucket: "perma-aips-1",
				},
			},
			want:        `{"s3":{"bucket":"perma-aips-1","region":""}}`,
			wantInvalid: true,
		},
		"Rejects invalid SFTP config": {
			config: types.LocationConfig{
				Value: &types.SFTPConfig{},
			},
			want:        `{"sftp":{"address":"","username":"","directory":""}}`,
			wantInvalid: true,
		},
		"Rejects invalid URL config": {
			config: types.LocationConfig{
				Value: &types.URLConfig{},
			},
			want:        `{"url":{"url":""}}`,
			wantInvalid: true,
		},
		"Rejects invalid AMSS config": {
			config: types.LocationConfig{
				Value: &types.AMSSConfig{},
			},
			want:        `{"amss":{"url":"","username":"","api_key":""}}`,
			wantInvalid: true,
		},
		"Rejects invalid config": {
			config:  types.LocationConfig{},
			wantErr: "unsupported config type: <nil>",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			blob, err := json.Marshal(tt.config)

			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Assert(t, blob == nil)
				return
			}

			assert.NilError(t, err)
			assert.DeepEqual(t, string(blob), tt.want)
			assert.Equal(t, tt.config.Value.Valid(), !tt.wantInvalid)
		})
	}
}

func TestLocationConfigDecoding(t *testing.T) {
	t.Parallel()

	type test struct {
		blob    string
		want    types.LocationConfig
		extra   func(c types.LocationConfig)
		wantErr string
	}
	for name, tt := range map[string]test{
		"Decodes S3 config": {
			blob: `{"s3":{"bucket":"perma-aips-1","region":"eu-west-1"}}`,
			want: types.LocationConfig{
				Value: &types.S3Config{
					Bucket: "perma-aips-1",
					Region: "eu-west-1",
				},
			},
			extra: func(c types.LocationConfig) {
				b, err := c.Value.OpenBucket(context.Background())
				assert.NilError(t, err)
				defer b.Close()

				// Use it even though we know it's not accessible.
				_, err = b.IsAccessible(context.Background())
				assert.ErrorContains(t, err, "static credentials are empty")
				assert.Equal(t, gcerrors.Code(err), gcerrors.Unknown)
			},
		},
		"Decodes SFTP config": {
			blob: `{"sftp":{"address":"sftp:22","username":"user","password":"secret","directory":"upload"}}`,
			want: types.LocationConfig{
				Value: &types.SFTPConfig{
					Address:   "sftp:22",
					Username:  "user",
					Password:  "secret",
					Directory: "upload",
				},
			},
		},
		"Decodes SFTP config without a password": {
			blob: `{"sftp":{"address":"sftp.example.com","port":2222,"username":"user","directory":"upload","private_key_path":"/keys/id_ed25519","known_hosts_path":"/keys/known_hosts"}}`,
			want: types.LocationConfig{
				Value: &types.SFTPConfig{
					Address:        "sftp.example.com",
					Port:           2222,
					Username:       "user",
					Directory:      "upload",
					PrivateKeyPath: "/keys/id_ed25519",
					KnownHostsPath: "/keys/known_hosts",
				},
			},
		},
		"Decodes SFTP config with a private key env var": {
			blob: `{"sftp":{"address":"sftp.example.com","username":"user","directory":"upload","private_key_env":"SFTP_KEY","private_key_passphrase_env":"SFTP_KEY_PASS"}}`,
			want: types.LocationConfig{
				// #nosec G101 -- Fake env var names.
				Value: &types.SFTPConfig{
					Address:                 "sftp.example.com",
					Username:                "user",
					Directory:               "upload",
					PrivateKeyEnv:           "SFTP_KEY",
					PrivateKeyPassphraseEnv: "SFTP_KEY_PASS",
				},
			},
		},
		"Decodes URL config": {
			blob: `{"url": {"url": "mem://test-bucket"}}`,
			want: types.LocationConfig{
				Value: &types.URLConfig{
					URL: "mem://test-bucket",
				},
			},
			extra: func(c types.LocationConfig) {
				b, err := c.Value.OpenBucket(context.Background())
				assert.NilError(t, err)
				defer b.Close()

				y, err := b.IsAccessible(context.Background())
				assert.NilError(t, err)
				assert.Equal(t, y, true)
			},
		},
		"Decodes SS config": {
			blob: `{"amss":{"url":"http://127.0.0.1:62081","username":"test","api_key":"secret"}}`,
			want: types.LocationConfig{
				Value: &types.AMSSConfig{
					URL:      "http://127.0.0.1:62081",
					Username: "test",
					APIKey:   "secret",
				},
			},
			extra: func(c types.LocationConfig) {
				b, err := c.Value.OpenBucket(context.Background())
				assert.NilError(t, err)
				b.Close()
			},
		},
		"Rejects URL config if invalid": {
			blob: `{"url": {"url": "foo://test-bucket"}}`,
			want: types.LocationConfig{
				Value: &types.URLConfig{
					URL: "foo://test-bucket",
				},
			},
			extra: func(c types.LocationConfig) {
				_, err := c.Value.OpenBucket(context.Background())
				assert.Error(t, err, `open bucket by URL: open blob.Bucket: no driver registered for "foo" for URL "foo://test-bucket"; available schemes: azblob, file, mem, s3, sftp`)
			},
		},
		"Rejects unknown config": {
			blob:    `{"xxxxxx":{}}`,
			wantErr: "undefined configuration document",
		},
		"Rejects case-insensitive config name": {
			blob:    `{"S3":{"bucket":"perma-aips-1","region":"eu-west-1"}}`,
			wantErr: "undefined configuration document",
		},
		"Rejects duplicate config name": {
			blob: `{
				"s3":{"bucket":"perma-aips-1","region":"eu-west-1"},
				"s3":{"bucket":"perma-aips-2","region":"eu-west-1"}
			}`,
			wantErr: "undefined configuration format",
		},
		"Rejects duplicate config field": {
			blob: `{
				"s3":{"bucket":"perma-aips-1","bucket":"perma-aips-2","region":"eu-west-1"}
			}`,
			wantErr: "undefined configuration format",
		},
		"Rejects unexpected JSON": {
			blob:    `[1, 2, 3]`,
			wantErr: "undefined configuration format",
		},
		"Rejects multiple configs (1)": {
			blob: `{
				"s3":{"bucket":"perma-aips-1","region":"eu-west-1"},
				"sftp":{"address":"sftp:22","username":"user","password":"secret","directory":"upload"}
			}`,
			wantErr: "multiple config values have been assigned",
		},
		"Rejects multiple configs (2)": {
			blob: `{
				"sftp":{"address":"sftp:22","username":"user","password":"secret","directory":"upload"},
				"s3":{"bucket":"perma-aips-1","region":"eu-west-1"}
			}`,
			wantErr: "multiple config values have been assigned",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := types.LocationConfig{}
			err := json.Unmarshal([]byte(tt.blob), &cfg)

			if tt.wantErr != "" {
				assert.Error(t, err, tt.wantErr)
				assert.DeepEqual(t, cfg, types.LocationConfig{})
				return
			}

			assert.NilError(t, err)
			assert.DeepEqual(t, cfg, tt.want)
			assert.Equal(t, cfg.Value.Valid(), true)

			if tt.extra != nil {
				tt.extra(cfg)
			}
		})
	}
}

// newKey returns a new SSH signer, and its PEM-encoded private key. The private
// key is encrypted when passphrase is not empty.
func newKey(t *testing.T, passphrase string) (gossh.Signer, string) {
	t.Helper()

	_, key, err := ed25519.GenerateKey(rand.Reader)
	assert.NilError(t, err)

	signer, err := gossh.NewSignerFromKey(key)
	assert.NilError(t, err)

	var block *pem.Block
	if passphrase == "" {
		block, err = gossh.MarshalPrivateKey(key, "")
	} else {
		block, err = gossh.MarshalPrivateKeyWithPassphrase(key, "", []byte(passphrase))
	}
	assert.NilError(t, err)

	return signer, string(pem.EncodeToMemory(block))
}

// startSFTPServer starts a test SFTP server that serves the local filesystem,
// and returns its address. The server accepts the given user when they provide
// the given password or one of the given keys.
func startSFTPServer(
	t *testing.T,
	hostKey gossh.Signer,
	user, password string,
	keys ...ssh.PublicKey,
) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NilError(t, err)

	srv := &ssh.Server{
		PasswordHandler: func(ctx ssh.Context, pass string) bool {
			return ctx.User() == user && pass == password
		},
		PublicKeyHandler: func(ctx ssh.Context, key ssh.PublicKey) bool {
			for _, k := range keys {
				if ctx.User() == user && ssh.KeysEqual(key, k) {
					return true
				}
			}
			return false
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": func(sess ssh.Session) {
				s, err := sftp.NewServer(sess)
				if err != nil {
					t.Errorf("SFTP server: %v", err)
					return
				}
				defer s.Close()
				_ = s.Serve() // Returns when the client disconnects.
			},
		},
	}
	srv.AddHostKey(hostKey)
	t.Cleanup(func() { _ = srv.Close() })

	go func() { _ = srv.Serve(ln) }()

	return ln.Addr().String()
}

// TestSFTPConfigOpenBucket is not parallel because it sets env vars.
func TestSFTPConfigOpenBucket(t *testing.T) {
	// Use reserved URL characters to check that they are escaped.
	const (
		user = "user@example.com"
		// #nosec G101 -- Fake password.
		password = "p@ss:/?#%&"
	)

	hostKey, _ := newKey(t, "")
	otherHostKey, _ := newKey(t, "")
	plainKey, plainPEM := newKey(t, "")
	encKey, encPEM := newKey(t, "passphrase")
	_, unknownPEM := newKey(t, "")

	addr := startSFTPServer(t, hostKey, user, password, plainKey.PublicKey(), encKey.PublicKey())
	host, portStr, err := net.SplitHostPort(addr)
	assert.NilError(t, err)
	port, err := strconv.Atoi(portStr)
	assert.NilError(t, err)

	dir := tfs.NewDir(t, "enduro-sftp",
		tfs.WithDir("my #1 upload? 100%", tfs.WithFile("test.txt", "Testing 1-2-3")),
		tfs.WithFile("a&b=c #1", plainPEM, tfs.WithMode(0o600)),
		tfs.WithFile("encrypted_key", encPEM, tfs.WithMode(0o600)),
		tfs.WithFile("known hosts&1", knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n"),
		tfs.WithFile("bad_known_hosts", knownhosts.Line([]string{addr}, otherHostKey.PublicKey())+"\n"),
		tfs.WithDir("home", tfs.WithDir(".ssh",
			tfs.WithFile("known_hosts", knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n"),
		)),
	)
	uploadDir := dir.Join("my #1 upload? 100%")
	knownHosts := dir.Join("known hosts&1")

	t.Setenv("HOME", dir.Join("home")) // For the default known_hosts path.
	t.Setenv("SSH_AUTH_SOCK", "")      // Don't use the developer's SSH agent.
	t.Setenv("ENDURO_TEST_KEY", plainPEM)
	t.Setenv("ENDURO_TEST_ENCRYPTED_KEY", encPEM)
	t.Setenv("ENDURO_TEST_UNKNOWN_KEY", unknownPEM)
	t.Setenv("ENDURO_TEST_PASSPHRASE", "passphrase")
	t.Setenv("ENDURO_TEST_BAD_PASSPHRASE", "wrong")

	type test struct {
		name string
		// config is completed with the server's user and upload directory.
		config  types.SFTPConfig
		wantErr string
	}
	for _, tt := range []test{
		{
			name: "Connects with a password",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				Password:       password,
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Connects using the port in the address",
			config: types.SFTPConfig{
				Address:        addr,
				Password:       password,
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Prefers the port field to the port in the address",
			config: types.SFTPConfig{
				Address:        net.JoinHostPort(host, "1"),
				Port:           port,
				Password:       password,
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Connects using the default known hosts path",
			config: types.SFTPConfig{
				Address:  host,
				Port:     port,
				Password: password,
			},
		},
		{
			name: "Connects with a private key path",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				PrivateKeyPath: dir.Join("a&b=c #1"),
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Connects with an encrypted private key path",
			// #nosec G101 -- Fake env var names.
			config: types.SFTPConfig{
				Address:                 host,
				Port:                    port,
				PrivateKeyPath:          dir.Join("encrypted_key"),
				PrivateKeyPassphraseEnv: "ENDURO_TEST_PASSPHRASE",
				KnownHostsPath:          knownHosts,
			},
		},
		{
			name: "Connects with a private key env var",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				PrivateKeyEnv:  "ENDURO_TEST_KEY",
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Connects with an encrypted private key env var",
			// #nosec G101 -- Fake env var names.
			config: types.SFTPConfig{
				Address:                 host,
				Port:                    port,
				PrivateKeyEnv:           "ENDURO_TEST_ENCRYPTED_KEY",
				PrivateKeyPassphraseEnv: "ENDURO_TEST_PASSPHRASE",
				KnownHostsPath:          knownHosts,
			},
		},
		{
			name: "Prefers the private key path to the env var and password",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				Password:       "wrong",
				PrivateKeyPath: dir.Join("a&b=c #1"),
				PrivateKeyEnv:  "ENDURO_TEST_UNKNOWN_KEY",
				KnownHostsPath: knownHosts,
			},
		},
		{
			name: "Errors when the password is wrong",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				Password:       "wrong",
				KnownHostsPath: knownHosts,
			},
			wantErr: "unable to authenticate",
		},
		{
			name: "Errors when the private key is not authorized",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				PrivateKeyEnv:  "ENDURO_TEST_UNKNOWN_KEY",
				KnownHostsPath: knownHosts,
			},
			wantErr: "unable to authenticate",
		},
		{
			name: "Errors when the passphrase is wrong",
			// #nosec G101 -- Fake env var names.
			config: types.SFTPConfig{
				Address:                 host,
				Port:                    port,
				PrivateKeyEnv:           "ENDURO_TEST_ENCRYPTED_KEY",
				PrivateKeyPassphraseEnv: "ENDURO_TEST_BAD_PASSPHRASE",
				KnownHostsPath:          knownHosts,
			},
			wantErr: "failed to parse private key",
		},
		{
			name: "Errors when there is no authentication method",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				KnownHostsPath: knownHosts,
			},
			wantErr: "no authentication available",
		},
		{
			name: "Errors when the host key doesn't match",
			config: types.SFTPConfig{
				Address:        host,
				Port:           port,
				Password:       password,
				KnownHostsPath: dir.Join("bad_known_hosts"),
			},
			wantErr: "knownhosts: key mismatch",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.Username = user
			tt.config.Directory = uploadDir

			b, err := tt.config.OpenBucket(t.Context())
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			assert.NilError(t, err)
			defer b.Close()

			got, err := b.ReadAll(t.Context(), "test.txt")
			assert.NilError(t, err)
			assert.Equal(t, string(got), "Testing 1-2-3")
		})
	}
}

// TestSFTPConfigOpenBucketAddress checks the address that OpenBucket dials when
// it can't be tested with a local server. The context is canceled so that no
// connection is made.
func TestSFTPConfigOpenBucketAddress(t *testing.T) {
	t.Parallel()

	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	assert.NilError(t, os.WriteFile(knownHosts, nil, 0o600))

	for name, tt := range map[string]struct {
		address string
		want    string
	}{
		"Defaults to port 22": {
			address: "127.0.0.1",
			want:    "failed to dial 127.0.0.1:22:",
		},
		"Defaults to port 22 for an IPv6 address": {
			address: "2001:db8::1",
			want:    "failed to dial [2001:db8::1]:22:",
		},
		"Defaults to port 22 for a bracketed IPv6 address": {
			address: "[2001:db8::1]",
			want:    "failed to dial [2001:db8::1]:22:",
		},
		"Uses the port in an IPv6 address": {
			address: "[2001:db8::1]:2222",
			want:    "failed to dial [2001:db8::1]:2222:",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := types.SFTPConfig{
				Address:        tt.address,
				Username:       "user",
				Password:       "secret",
				KnownHostsPath: knownHosts,
			}.OpenBucket(ctx)
			assert.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, "operation was canceled")
		})
	}
}
