package config_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/artefactual-sdps/temporal-activities/bagcreate"
	"github.com/google/uuid"
	"go.artefactual.dev/tools/bucket"
	"go.artefactual.dev/tools/clientauth"
	"go.artefactual.dev/tools/log"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/fs"

	"github.com/artefactual-sdps/enduro/internal/a3m"
	"github.com/artefactual-sdps/enduro/internal/am"
	"github.com/artefactual-sdps/enduro/internal/api"
	"github.com/artefactual-sdps/enduro/internal/auth"
	"github.com/artefactual-sdps/enduro/internal/bagit"
	"github.com/artefactual-sdps/enduro/internal/childwf"
	"github.com/artefactual-sdps/enduro/internal/config"
	"github.com/artefactual-sdps/enduro/internal/enums"
	"github.com/artefactual-sdps/enduro/internal/ingest"
	"github.com/artefactual-sdps/enduro/internal/pres"
	"github.com/artefactual-sdps/enduro/internal/sipsource"
	"github.com/artefactual-sdps/enduro/internal/storage"
	"github.com/artefactual-sdps/enduro/internal/storage/types"
	"github.com/artefactual-sdps/enduro/internal/temporal"
	"github.com/artefactual-sdps/enduro/internal/transfersource"
	"github.com/artefactual-sdps/enduro/internal/watcher"
)

const testConfig = `# Config
logFormat = "text"
debugListen = "127.0.0.1:9001"

[temporal]
address = "host:port"

[api]
listen = "https://example.com:9000"
CORSOrigin = "https://*.example.com"

[api.log]
path = "stdout"
level = "WARN"
format = "text"

[api.auth]
enabled = true

[[api.auth.oidc]]
providerURL = "https://idp.example.com/realms/enduro-public"
clientID = "enduro"
[api.auth.oidc.abac]
enabled = true
claimPath = "enduro"
rolesMapping = '{"admin": ["*"], "operator": ["ingest:sips:list", "ingest:sips:workflows:list", "ingest:sips:read", "ingest:sips:upload"], "readonly": ["ingest:sips:list", "ingest:sips:workflows:list", "ingest:sips:read"]}'

[[api.auth.oidc]]
providerURL = "https://idp.example.com/realms/enduro-internal"
clientID = "enduro-s2s"
skipEmailVerifiedCheck = true

[bagit]
checksumAlgorithm = "sha256"

[bagitValidator]
cacheDir = "/home/enduro/bagvalidator_cache"
poolSize = 2

[ingest.storage]
address = "storage-api:9000"
defaultPermanentLocationId = "f2cc963f-c14d-4eaa-b950-bd207189a1f1"

[ingest.storage.oidc]
enabled = true
providerURL = "https://idp.example.com/realms/enduro-internal"
clientID = "enduro-worker"
clientSecret = "placeholder-value"
scopes = "openid,profile"
audience = "enduro-s2s"
tokenExpiryLeeway = "60s"
retryMaxAttempts = 5
retryInitialInterval = "600ms"
retryMaxInterval = "5s"
retryBackoffCoefficient = 1.5

[[childWorkflows]]
type = "preprocessing"
taskQueue = "preprocessing"
workflowName = "preprocessing"
sharedPath = "/home/enduro/shared"

[[childWorkflows]]
type = "poststorage"
taskQueue = "poststorage"
workflowName = "poststorage"

[sipsource]
id = "e6ddb29a-66d1-480e-82eb-fcfef1c825c5"
name = "SIP source"
retentionPeriod = "24h"
deleteFailedSIPAfter = "1h"

[sipsource.bucket]
url = "mem://"

[[watcher.filesystem]]
name = "immediate"
path = "/tmp/immediate"
retentionPeriod = "1m"
deleteFailedSIPAfter = "10s"
`

func TestLogFormatLoggerFormat(t *testing.T) {
	t.Parallel()

	assert.Equal(t, config.LogFormatJSON.LoggerFormat(), log.FormatJSON)
	assert.Equal(t, config.LogFormatText.LoggerFormat(), log.FormatText)
}

func TestConfigRead(t *testing.T) {
	t.Parallel()

	type test struct {
		name            string
		config          string
		want            config.Configuration
		wantErr         string
		wantErrContains string
	}
	for _, tc := range []test{
		{
			name:   "Loads TOML configs",
			config: testConfig,
			want: config.Configuration{
				LogFormat:   config.LogFormatText,
				DebugListen: "127.0.0.1:9001",
				A3m: a3m.Config{
					Processing: a3m.ProcessingDefault,
				},
				AM: am.Config{
					Capacity:     20,
					PollInterval: 10 * time.Second,
				},
				API: api.Config{
					Listen: "https://example.com:9000",
					Auth: auth.Config{
						Enabled: true,
						OIDC: auth.OIDCConfigs{
							{
								ProviderURL: "https://idp.example.com/realms/enduro-public",
								ClientID:    "enduro",
								ABAC: auth.OIDCABACConfig{
									Enabled:   true,
									ClaimPath: "enduro",
									RolesMapping: map[string][]string{
										"admin":    {"*"},
										"operator": {"ingest:sips:list", "ingest:sips:workflows:list", "ingest:sips:read", "ingest:sips:upload"},
										"readonly": {"ingest:sips:list", "ingest:sips:workflows:list", "ingest:sips:read"},
									},
								},
							},
							{
								ProviderURL:            "https://idp.example.com/realms/enduro-internal",
								ClientID:               "enduro-s2s",
								SkipEmailVerifiedCheck: true,
							},
						},
					},
					CORSOrigin: "https://*.example.com",
					Log: api.LogConfig{
						Path:   "stdout",
						Level:  slog.LevelWarn,
						Format: api.LogFormatText,
					},
				},
				InternalAPI: api.Config{
					Log: api.LogConfig{
						Format: api.LogFormatJSON,
						Level:  slog.LevelInfo,
					},
				},
				BagIt: bagcreate.Config{
					ChecksumAlgorithm: "sha256",
				},
				BagItValidator: bagit.ValidatorConfig{
					CacheDir: "/home/enduro/bagvalidator_cache",
					PoolSize: 2,
				},
				ChildWorkflows: childwf.Configs{
					{
						Type:         "preprocessing",
						TaskQueue:    "preprocessing",
						WorkflowName: "preprocessing",
						SharedPath:   "/home/enduro/shared",
					},
					{
						Type:         "poststorage",
						TaskQueue:    "poststorage",
						WorkflowName: "poststorage",
					},
				},
				Ingest: ingest.Config{
					Storage: ingest.StorageConfig{
						Address:                    "storage-api:9000",
						DefaultPermanentLocationID: uuid.MustParse("f2cc963f-c14d-4eaa-b950-bd207189a1f1"),
						OIDC: ingest.StorageOIDCConfig{
							Enabled: true,
							OIDCAccessTokenProviderConfig: clientauth.OIDCAccessTokenProviderConfig{ // #nosec G101 -- test-only placeholder credential.
								ProviderURL:             "https://idp.example.com/realms/enduro-internal",
								ClientID:                "enduro-worker",
								ClientSecret:            "placeholder-value",
								Scopes:                  []string{"openid", "profile"},
								Audience:                "enduro-s2s",
								TokenExpiryLeeway:       60 * time.Second,
								RetryMaxAttempts:        5,
								RetryInitialInterval:    600 * time.Millisecond,
								RetryMaxInterval:        5 * time.Second,
								RetryBackoffCoefficient: 1.5,
							},
						},
					},
				},
				Preservation: pres.Config{
					TaskQueue: "a3m",
				},
				Storage: storage.Config{
					TaskQueue: "global",
				},
				Temporal: temporal.Config{
					Address:   "host:port",
					TaskQueue: "global",
				},
				Upload: ingest.UploadConfig{
					MaxSize: 4294967296,
				},
				SIPSource: sipsource.Config{
					ID:   uuid.MustParse("e6ddb29a-66d1-480e-82eb-fcfef1c825c5"),
					Name: "SIP source",
					Bucket: &bucket.Config{
						URL: "mem://",
					},
					RetentionPeriod:      new(24 * time.Hour),
					DeleteFailedSIPAfter: new(time.Hour),
				},
				Watcher: watcher.Config{
					Filesystem: []*watcher.FilesystemConfig{
						{
							Name:                 "immediate",
							Path:                 "/tmp/immediate",
							WorkflowType:         enums.WorkflowTypeCreateAip,
							RetentionPeriod:      new(time.Minute),
							DeleteFailedSIPAfter: new(10 * time.Second),
						},
					},
				},
			},
		},
		{
			name: "Sets default values for missing config options",
			config: `[ingest.storage]
address = "storage-api:9000"
defaultPermanentLocationId = "f2cc963f-c14d-4eaa-b950-bd207189a1f1"

[sipsource]
id = "e6ddb29a-66d1-480e-82eb-fcfef1c825c5"
name = "SIP source"

[sipsource.bucket]
url = "mem://"

[[watcher.filesystem]]
name = "immediate"
`,
			want: config.Configuration{
				LogFormat:   config.LogFormatJSON,
				DebugListen: "127.0.0.1:9001",
				A3m: a3m.Config{
					Processing: a3m.ProcessingDefault,
				},
				AM: am.Config{
					Capacity:     20,
					PollInterval: 10 * time.Second,
				},
				API: api.Config{
					Listen:     "127.0.0.1:9000",
					CORSOrigin: "127.0.0.1:9000",
					Log: api.LogConfig{
						Format: api.LogFormatJSON,
						Level:  slog.LevelInfo,
					},
				},
				InternalAPI: api.Config{
					Log: api.LogConfig{
						Format: api.LogFormatJSON,
						Level:  slog.LevelInfo,
					},
				},
				BagIt: bagcreate.Config{
					ChecksumAlgorithm: "sha512",
				},
				BagItValidator: bagit.ValidatorConfig{
					PoolSize: 1,
				},
				Ingest: ingest.Config{
					Storage: ingest.StorageConfig{
						Address:                    "storage-api:9000",
						DefaultPermanentLocationID: uuid.MustParse("f2cc963f-c14d-4eaa-b950-bd207189a1f1"),
					},
				},
				Preservation: pres.Config{
					TaskQueue: "a3m",
				},
				Storage: storage.Config{
					TaskQueue: "global",
				},
				Temporal: temporal.Config{
					TaskQueue: "global",
				},
				Upload: ingest.UploadConfig{
					MaxSize: 4294967296,
				},
				SIPSource: sipsource.Config{
					ID:   uuid.MustParse("e6ddb29a-66d1-480e-82eb-fcfef1c825c5"),
					Name: "SIP source",
					Bucket: &bucket.Config{
						URL: "mem://",
					},
				},
				Watcher: watcher.Config{
					Filesystem: []*watcher.FilesystemConfig{
						{
							Name:                 "immediate",
							WorkflowType:         enums.WorkflowTypeCreateAip,
							RetentionPeriod:      new(time.Duration),
							DeleteFailedSIPAfter: new(time.Duration),
						},
					},
				},
			},
		},
		{
			name: "Returns error if log format is invalid",
			config: `logFormat = "invalid"

[ingest.storage]
address = "storage-api:9000"
defaultPermanentLocationId = "f2cc963f-c14d-4eaa-b950-bd207189a1f1"`,
			wantErr: `failed to validate the provided config: LogFormat: unsupported value "invalid" (use "json" or "text")`,
		},
		{
			name: "Returns error if string to UUID hook fails",
			config: `[ingest.storage]
defaultPermanentLocationId = "not-a-uuid"`,
			wantErrContains: `'Ingest.Storage.DefaultPermanentLocationID' invalid UUID length: 10`,
		},
		{
			name: "Returns error if string to map hook fails",
			config: `[api.auth.oidc.abac]
rolesMapping = "not-a-json"`,
			wantErrContains: `'API.Auth.OIDC[0].ABAC.RolesMapping' invalid character 'o' in literal null (expecting 'u')`,
		},
		{
			name: "Returns error if string to log level hook fails",
			config: `[api.log]
level = "panic"`,
			wantErrContains: `'API.Log.Level' invalid log level 'panic', valid values are: debug, info, warn, error`,
		},
		{
			name: "Returns error if validation fails",
			config: `[ingest.storage]
address = "storage-api:9000"
defaultPermanentLocationId = "f2cc963f-c14d-4eaa-b950-bd207189a1f1"

[a3m.processing]
aipCompressionLevel = 10`,
			wantErr: "failed to validate the provided config: AipCompressionLevel: 10 is outside valid range (0 to 9)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := fs.NewDir(t, "",
				fs.WithFile("enduro-config.toml", tc.config),
			)
			configFile := tmpDir.Join("enduro-config.toml")

			var c config.Configuration
			found, configFileUsed, err := config.Read(&c, configFile)
			if tc.wantErrContains != "" {
				assert.ErrorContains(t, err, "failed to unmarshal configuration:")
				assert.ErrorContains(t, err, tc.wantErrContains)
				return
			}
			if tc.wantErr != "" {
				assert.Error(t, err, tc.wantErr)
				return
			}

			assert.NilError(t, err)
			assert.Equal(t, found, true)
			assert.Equal(t, configFileUsed, configFile)

			assert.NilError(t, c.Validate())
			assert.DeepEqual(t, c, tc.want)
		})
	}
}

func TestConfigReadTransferSource(t *testing.T) {
	// This test isn't parallel because it sets env vars. The transfer source
	// isn't in the config file.
	t.Setenv("ENDURO_AM_TRANSFERSOURCE_SFTP_ADDRESS", "sftp.example.com")
	t.Setenv("ENDURO_AM_TRANSFERSOURCE_SFTP_PORT", "2222")
	t.Setenv("ENDURO_AM_TRANSFERSOURCE_SFTP_USERNAME", "user")
	t.Setenv("ENDURO_AM_TRANSFERSOURCE_SFTP_PRIVATEKEYPATH", "/keys/id_ed25519")

	dir := fs.NewDir(t, "", fs.WithFile("enduro.toml", testConfig))

	var c config.Configuration
	_, _, err := config.Read(&c, dir.Join("enduro.toml"))
	assert.NilError(t, err)
	assert.DeepEqual(t, c.AM.TransferSource, transfersource.Config{
		SFTP: types.SFTPConfig{
			Address:        "sftp.example.com",
			Port:           2222,
			Username:       "user",
			PrivateKeyPath: "/keys/id_ed25519",
		},
	})

	t.Setenv("ENDURO_AM_TRANSFERSOURCE_URL", "file:///transfers")
	_, _, err = config.Read(&config.Configuration{}, dir.Join("enduro.toml"))
	assert.ErrorContains(t, err, "transfer source: only one of url, bucket, or sftp can be set")
}
