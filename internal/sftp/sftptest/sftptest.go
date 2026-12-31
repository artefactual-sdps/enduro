// Package sftptest provides an SFTP server for tests.
package sftptest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"testing"

	"github.com/gliderlabs/ssh"
	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"gotest.tools/v3/assert"
)

// NewKey returns a new SSH signer, and its PEM-encoded private key. The private
// key is encrypted when passphrase is not empty.
func NewKey(t *testing.T, passphrase string) (gossh.Signer, string) {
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

// StartServer starts a test SFTP server that serves the local filesystem,
// and returns its address. The server accepts the given user when they provide
// the given password or one of the given keys.
func StartServer(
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
