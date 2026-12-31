// Package sftp connects to an SFTP server using the deprecated [am.sftp]
// config. New code should use the transfersource package, or an SFTP storage
// location, instead.
package sftp

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-logr/logr"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// AuthError represents an SFTP authentication error.
type AuthError struct {
	Message string
}

// Error implements the error interface.
func (e *AuthError) Error() string {
	return fmt.Sprintf("auth: %s", e.Message)
}

// NewAuthError returns a pointer to a new AuthError from the underlying |e|
// error message.
func NewAuthError(e error) error {
	return &AuthError{Message: e.Error()}
}

// Dial connects to an SSH host and creates an SFTP client on the connection.
// The connection must be closed when it's no longer needed, to prevent leaks.
func Dial(ctx context.Context, logger logr.Logger, cfg Config) (*Connection, error) {
	cfg.SetDefaults()

	sshClient, err := sshConnect(ctx, logger, cfg)
	if err != nil {
		return nil, err
	}

	client, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, fmt.Errorf("start SFTP subsystem: %v", err)
	}

	return &Connection{Client: client, sshClient: sshClient}, nil
}

// Connection represents an SFTP connection and the underlying SSH connection.
type Connection struct {
	*sftp.Client
	sshClient *ssh.Client
}

// Close closes the SFTP connection then the underlying SSH connection.
func (c *Connection) Close() error {
	var errs error

	if c.Client != nil {
		if err := c.Client.Close(); err != nil {
			errs = errors.Join(err, errs)
		}
	}

	if c.sshClient != nil {
		if err := c.sshClient.Close(); err != nil {
			errs = errors.Join(err, errs)
		}
	}

	return errs
}
