package transfersource

import (
	"errors"
	"fmt"
	"net/url"

	"go.artefactual.dev/tools/bucket"

	"github.com/artefactual-sdps/enduro/internal/storage/types"
)

const (
	schemeFile = "file"
	schemeSFTP = "sftp"
)

// Config configures the transfer source location. Exactly one of URL, Bucket,
// or SFTP should be set.
type Config struct {
	// Config holds the URL, S3, and Azure settings. The URL may use any scheme
	// supported by Enduro (e.g. "file", "sftp", "s3", "azblob").
	bucket.Config `mapstructure:",squash"`

	// SFTP configures a location on an SFTP server.
	SFTP types.SFTPConfig
}

// IsEmpty returns true when no location is configured.
func (c Config) IsEmpty() bool {
	return c.URL == "" && c.Bucket == "" && c.SFTP == (types.SFTPConfig{})
}

// Validate implements config.ConfigurationValidator. An empty config is valid,
// because a transfer source is only needed when using Archivematica.
func (c Config) Validate() error {
	var n int
	for _, set := range []bool{c.URL != "", c.Bucket != "", c.SFTP != (types.SFTPConfig{})} {
		if set {
			n++
		}
	}
	if n > 1 {
		return errors.New("transfer source: only one of url, bucket, or sftp can be set")
	}

	if c.SFTP != (types.SFTPConfig{}) && !c.SFTP.Valid() {
		return errors.New("transfer source: sftp: address and username are required")
	}

	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil {
			// Don't include the error, it contains the URL and any password.
			return errors.New("transfer source: invalid url")
		}
		if u.Scheme == schemeFile || u.Scheme == schemeSFTP {
			for _, param := range []string{"prefix", "key"} {
				if u.Query().Has(param) {
					return fmt.Errorf(
						"transfer source: %q is not supported in a %s url, add the directory to the url path instead",
						param, u.Scheme,
					)
				}
			}
		}
	}

	return nil
}
