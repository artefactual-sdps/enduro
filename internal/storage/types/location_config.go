package types

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	_ "github.com/TuSKan/gocloud-ext/blob/sftpblob"
	"go.artefactual.dev/tools/bucket"
	"gocloud.dev/blob"

	"github.com/artefactual-sdps/enduro/internal/storage/ssblob"
)

type configVal interface {
	Valid() bool
	OpenBucket(context.Context) (*blob.Bucket, error)
}

// LocationConfig wraps the backend-specific configuration for a storage
// location.
//
// Value holds one backend config that satisfies configVal. The built-in config
// implementations are S3Config, SFTPConfig, URLConfig, and AMSSConfig. JSON
// encoding and decoding recognize those four shapes, and decoding rejects
// documents that describe more than one of them.
//
// Each config validates itself and can open the location as a
// gocloud.dev/blob bucket, which is how most callers use it. A few callers
// still care about the concrete backend type, mainly when converting config for
// the API or persistence layers and for AMSS-specific operations such as using
// the shared HTTP client or calling Storage Service deletion APIs.
//
// TODO: treat LocationConfig as persisted backend data only. Build a runtime
// location backend from it, then expose behavior through small capability
// interfaces or adapters. Blob bucket access should be one capability, not the
// definition of the whole abstraction.
type LocationConfig struct {
	Value configVal
}

type configTypes struct {
	S3         *S3Config   `json:"s3,omitempty"`
	SFTPConfig *SFTPConfig `json:"sftp,omitempty"`
	URLConfig  *URLConfig  `json:"url,omitempty"`
	AMSSConfig *AMSSConfig `json:"amss,omitempty"`
}

func (c LocationConfig) MarshalJSON() ([]byte, error) {
	types := configTypes{}

	switch c := c.Value.(type) {
	case *S3Config:
		types.S3 = c
	case *SFTPConfig:
		types.SFTPConfig = c
	case *URLConfig:
		types.URLConfig = c
	case *AMSSConfig:
		types.AMSSConfig = c
	default:
		return nil, fmt.Errorf("unsupported config type: %T", c)
	}

	return json.Marshal(types)
}

func (c *LocationConfig) UnmarshalJSON(blob []byte) error {
	// Raise an error if the doc describes multiple configs.
	keys := map[string]jsontext.Value{}
	err := json.Unmarshal(blob, &keys)
	if err != nil {
		return errors.New("undefined configuration format")
	}
	if len(keys) > 1 {
		return errors.New("multiple config values have been assigned")
	}

	types := configTypes{}
	if err := json.Unmarshal(blob, &types); err != nil {
		return err
	}

	switch {
	case types.S3 != nil:
		c.Value = types.S3
	case types.SFTPConfig != nil:
		c.Value = types.SFTPConfig
	case types.URLConfig != nil:
		c.Value = types.URLConfig
	case types.AMSSConfig != nil:
		c.Value = types.AMSSConfig

	default:
		return errors.New("undefined configuration document")
	}

	return nil
}

type S3Config struct {
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	Endpoint  string `json:"endpoint,omitempty"`
	PathStyle bool   `json:"path_style,omitzero"`
	Profile   string `json:"profile,omitempty"`
	Key       string `json:"key,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Token     string `json:"token,omitempty"`
}

func (c S3Config) Valid() bool {
	if c.Bucket == "" || c.Region == "" {
		return false
	}

	return true
}

func (c S3Config) OpenBucket(ctx context.Context) (*blob.Bucket, error) {
	return bucket.NewWithConfig(ctx, &bucket.Config{
		Endpoint:  c.Endpoint,
		Bucket:    c.Bucket,
		AccessKey: c.Key,
		SecretKey: c.Secret,
		Token:     c.Token,
		Profile:   c.Profile,
		Region:    c.Region,
		PathStyle: c.PathStyle,
	})
}

type SFTPConfig struct {
	// Address is the SFTP server host name or IP address. It may include a
	// port (e.g. "example.com:2222") for legacy reasons, but setting Port is
	// preferred.
	Address string `json:"address"`

	// Port is the SFTP server port. It overrides any port in Address. If
	// neither is set the port defaults to 22.
	Port int `json:"port,omitzero"`

	// Username is the user used to connect to the server.
	Username string `json:"username"`

	// Password is an optional password for server authentication. It is
	// ignored when PrivateKeyPath or PrivateKeyEnv is set. Private key
	// authentication is preferred, because it avoids storing a password in
	// plain text and disclosing it to the server.
	Password string `json:"password,omitempty"`

	// Directory is the target directory on the SFTP server, relative to the
	// server's root directory (e.g. "upload" is "/upload").
	Directory string `json:"directory"`

	// PrivateKeyPath is an optional path to an SSH private key file to use for
	// authentication. Make sure the file permissions only allow access to the
	// necessary user.
	PrivateKeyPath string `json:"private_key_path,omitempty"`

	// PrivateKeyEnv is the optional name of an environment variable holding a
	// PEM-encoded SSH private key to use for authentication. The key must
	// contain real newlines, not escaped ("\n") ones. It is ignored when
	// PrivateKeyPath is set.
	PrivateKeyEnv string `json:"private_key_env,omitempty"`

	// PrivateKeyPassphraseEnv is the optional name of an environment variable
	// holding the passphrase of the private key set by PrivateKeyPath or
	// PrivateKeyEnv. It must only be set when the private key is encrypted.
	PrivateKeyPassphraseEnv string `json:"private_key_passphrase_env,omitempty"`

	// KnownHostsPath is an optional path to an SSH "known_hosts" file used to
	// verify the server's host key. It defaults to "~/.ssh/known_hosts". The
	// host key is always verified, so the file must exist and include the
	// server's key.
	KnownHostsPath string `json:"known_hosts_path,omitempty"`
}

func (c SFTPConfig) Valid() bool {
	if c.Address == "" || c.Username == "" {
		return false
	}
	return true
}

func (c SFTPConfig) OpenBucket(ctx context.Context) (*blob.Bucket, error) {
	return blob.OpenBucket(ctx, c.url())
}

// url returns SFTPConfig as a URL string, using the "sftp" scheme, with any
// reserved characters escaped.
//
// The URL port will take Port when set, but including the port in the Address
// field (e.g. "example.com:2222") is also supported for legacy reasons. If the
// port is not set by Port or Address it defaults to 22.
//
// The URL includes the password, so it must not be logged.
func (c SFTPConfig) url() string {
	user := url.User(c.Username)
	if c.Password != "" {
		user = url.UserPassword(c.Username, c.Password)
	}

	// Locations saved before the Port field was added may include the port in
	// the address (e.g. "example.com:22").
	host, port := c.Address, ""
	if h, p, err := net.SplitHostPort(c.Address); err == nil {
		host, port = h, p
	}
	if c.Port != 0 {
		port = strconv.Itoa(c.Port)
	}
	if port == "" {
		port = "22"
	}

	// JoinHostPort adds the brackets required by IPv6 addresses.
	host = strings.Trim(host, "[]")

	// Don't write a ".attrs" metadata file for each file uploaded.
	params := url.Values{"metadata": {"skip"}}
	if c.PrivateKeyPath != "" {
		params.Set("private_key_path", c.PrivateKeyPath)
	}
	if c.PrivateKeyEnv != "" {
		params.Set("private_key_env", c.PrivateKeyEnv)
	}
	if c.PrivateKeyPassphraseEnv != "" {
		params.Set("private_key_passphrase_env", c.PrivateKeyPassphraseEnv)
	}
	if c.KnownHostsPath != "" {
		params.Set("known_hosts_path", c.KnownHostsPath)
	}

	u := url.URL{
		Scheme:   "sftp",
		User:     user,
		Host:     net.JoinHostPort(host, port),
		Path:     "/" + c.Directory,
		RawQuery: params.Encode(),
	}

	return u.String()
}

type URLConfig struct {
	URL string `json:"url"`
}

func (c URLConfig) Valid() bool {
	return c.URL != ""
}

func (c URLConfig) OpenBucket(ctx context.Context) (*blob.Bucket, error) {
	b, err := blob.OpenBucket(ctx, c.URL)
	if err != nil {
		return nil, fmt.Errorf("open bucket by URL: %v", err)
	}
	return b, nil
}

type AMSSConfig struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	APIKey   string `json:"api_key"`
}

func (c AMSSConfig) Valid() bool {
	return c.URL != "" && c.Username != "" && c.APIKey != ""
}

func (c AMSSConfig) OpenBucket(ctx context.Context) (*blob.Bucket, error) {
	return c.OpenBucketWithHTTPClient(ctx, nil)
}

func (c AMSSConfig) OpenBucketWithHTTPClient(ctx context.Context, httpClient *http.Client) (*blob.Bucket, error) {
	opts := ssblob.Options{
		URL:        c.URL,
		Username:   c.Username,
		Key:        c.APIKey,
		HTTPClient: httpClient,
	}
	b, err := ssblob.OpenBucket(&opts)
	if err != nil {
		return nil, fmt.Errorf("open bucket by Storage Service: %v", err)
	}
	return b, nil
}
