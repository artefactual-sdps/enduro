package sftp_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/gliderlabs/ssh"
	"github.com/go-logr/logr"
	gosftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"gotest.tools/v3/assert"
	tfs "gotest.tools/v3/fs"

	"github.com/artefactual-sdps/enduro/internal/sftp"
)

// pubkeyHandler returns a handler that checks the client's public key against
// the keys in the authorized_keys file.
func pubKeyHandler(t *testing.T, key ssh.PublicKey) bool {
	file, err := os.Open("./testdata/authorized_keys")
	if err != nil {
		t.Fatalf("SFTP server: couldn't open authorized_keys file: %s", err)
	}

	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		allowed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(scanner.Text()))
		if err != nil {
			t.Fatalf("SFTP server: couldn't parse authorized keys: %s", err)
		}
		if ssh.KeysEqual(key, allowed) {
			return true
		}
	}

	t.Log("SFTP server: unknown key provided.")
	return false
}

// HostKeySigner signs messages from the server to the client and allows the
// client to confirm the host key signature.
func hostKeySigner() (gossh.Signer, error) {
	keyfile := "./testdata/serverkeys/test_rsa"

	key, err := os.ReadFile(keyfile)
	if err != nil {
		return nil, fmt.Errorf("read keyfile %q, %v\n", keyfile, err)
	}

	signer, err := gossh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %v\n", err)
	}

	return signer, nil
}

// SftpHandler starts the SFTP subsystem.
func sftpHandler(sess ssh.Session) {
	debugStream := io.Discard
	serverOptions := []gosftp.ServerOption{
		gosftp.WithDebug(debugStream),
	}
	server, err := gosftp.NewServer(
		sess,
		serverOptions...,
	)
	if err != nil {
		log.Fatalf("SFTP server init error: %s", err)
	}
	if err := server.Serve(); err == io.EOF {
		server.Close()
		fmt.Println("SFTP client exited session.")
	} else if err != nil {
		fmt.Println("SFTP server completed with error:", err)
	}
}

// StartSFTPServer starts a test SFTP server, and returns its host and port.
func startSFTPServer(t *testing.T) (string, string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NilError(t, err)

	addr := ln.Addr().String()
	host, port, err := net.SplitHostPort(addr)
	assert.NilError(t, err)

	srv := ssh.Server{
		Addr: addr,
		Handler: func(s ssh.Session) {
			authorizedKey := gossh.MarshalAuthorizedKey(s.PublicKey())
			io.WriteString(s, fmt.Sprintf("public key used by %s:\n", s.User()))
			s.Write(authorizedKey)
		},
		PublicKeyHandler: func(ctx ssh.Context, key ssh.PublicKey) bool {
			return pubKeyHandler(t, key)
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": sftpHandler,
		},
	}
	t.Cleanup(func() { _ = srv.Close() })

	signer, err := hostKeySigner()
	if err != nil {
		t.Fatalf("SFTP server: couldn't create host key signer: %v", err)
	}
	srv.AddHostKey(signer)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	// Wait for the server to be ready
	func() {
		for {
			select {
			case err := <-errCh:
				t.Fatalf("SFTP server: failed to start: %v", err)
			default:
				conn, err := net.DialTimeout("tcp", addr, 1*time.Second)
				if err == nil {
					conn.Close()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()

	return host, port
}

func TestDial(t *testing.T) {
	t.Parallel()

	host, port := startSFTPServer(t)

	// Find an open port and close its listener so the address can be used to
	// test a bad SFTP server address.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Couldn't start listener: %v", err)
	}
	badHost, badPort, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("Couldn't parse listener address: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("Couldn't close listener: %v", err)
	}

	type test struct {
		name    string
		cfg     sftp.Config
		wantErr error
	}
	for _, tc := range []test{
		{
			name: "Connects using a private key",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: knownHostsFile(t, host, port),
				PrivateKey: sftp.PrivateKey{
					Path: "./testdata/clientkeys/test_ed25519",
				},
			},
		},
		{
			name: "Connects using an encrypted private key",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: knownHostsFile(t, host, port),
				PrivateKey: sftp.PrivateKey{
					Path:       "./testdata/clientkeys/test_pass_rsa",
					Passphrase: "Backpack-Spirits6-Bronzing",
				},
			},
		},
		{
			name: "Errors when the key passphrase is wrong",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: knownHostsFile(t, host, port),
				PrivateKey: sftp.PrivateKey{
					Path:       "./testdata/clientkeys/test_pass_rsa",
					Passphrase: "wrong",
				},
			},
			wantErr: &sftp.AuthError{
				Message: "ssh: parse private key with passphrase: x509: decryption password incorrect",
			},
		},
		{
			name: "Errors when the SFTP server isn't there",
			cfg: sftp.Config{
				Host:           badHost,
				Port:           badPort,
				KnownHostsFile: knownHostsFile(t, host, port),
				PrivateKey: sftp.PrivateKey{
					Path: "./testdata/clientkeys/test_ed25519",
				},
			},
			wantErr: fmt.Errorf(
				"ssh: connect: dial tcp %s:%s: connect: connection refused",
				badHost, badPort,
			),
		},
		{
			name: "Errors when the private key is not recognized",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: knownHostsFile(t, host, port),
				PrivateKey: sftp.PrivateKey{
					Path: "./testdata/clientkeys/test_unk_ed25519",
				},
			},
			wantErr: &sftp.AuthError{
				Message: "ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain",
			},
		},
		{
			name: "Errors when the host key is not in known_hosts",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: "./testdata/empty_file",
				PrivateKey: sftp.PrivateKey{
					Path: "./testdata/clientkeys/test_ed25519",
				},
			},
			wantErr: &sftp.AuthError{
				Message: "ssh: handshake failed: knownhosts: key is unknown",
			},
		},
		{
			name: "Errors when the known_hosts file doesn't exist",
			cfg: sftp.Config{
				Host:           host,
				Port:           port,
				KnownHostsFile: "./testdata/missing",
				PrivateKey: sftp.PrivateKey{
					Path: "./testdata/clientkeys/test_ed25519",
				},
			},
			wantErr: &sftp.AuthError{
				Message: "ssh: parse known_hosts: open testdata/missing: no such file or directory",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn, err := sftp.Dial(t.Context(), logr.Discard(), tc.cfg)
			if tc.wantErr != nil {
				assert.Error(t, err, tc.wantErr.Error())
				assert.Assert(t, reflect.TypeOf(err) == reflect.TypeOf(tc.wantErr))
				return
			}
			assert.NilError(t, err)

			_, err = conn.Getwd()
			assert.NilError(t, err)
			assert.NilError(t, conn.Close())
		})
	}
}

// knownHostsFile returns the path to a known_hosts file with the given host:port.
func knownHostsFile(t *testing.T, host, port string) string {
	t.Helper()

	blob, err := os.ReadFile("./testdata/known_hosts")
	assert.NilError(t, err)

	addr := fmt.Sprintf("[%s]:%s", host, port)
	blob = bytes.Replace(blob, []byte("[127.0.0.1]:2222"), []byte(addr), 1)

	return tfs.NewFile(t, "", tfs.WithBytes(blob)).Path()
}
