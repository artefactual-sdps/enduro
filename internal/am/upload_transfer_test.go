package am_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"go.artefactual.dev/tools/mockutil"
	"go.artefactual.dev/tools/temporal"
	temporalsdk_activity "go.temporal.io/sdk/activity"
	temporalsdk_converter "go.temporal.io/sdk/converter"
	temporalsdk_testsuite "go.temporal.io/sdk/testsuite"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"
	tfs "gotest.tools/v3/fs"

	"github.com/artefactual-sdps/enduro/internal/am"
	"github.com/artefactual-sdps/enduro/internal/transfersource"
	"github.com/artefactual-sdps/enduro/internal/transfersource/fake"
)

func TestUploadTransferActivity(t *testing.T) {
	t.Parallel()

	const errPrefix = "activity error (type: UploadTransferActivity, scheduledEventID: 0, startedEventID: 0, identity: ): UploadTransferActivity: "

	td := tfs.NewDir(t, "enduro-upload-transfer-test",
		tfs.WithDir("transfer",
			tfs.WithFile("one.txt", "Testing"),
			tfs.WithDir("nested", tfs.WithFile("two.txt", " 1-2-3!")),
		),
	)
	src := td.Join("transfer")

	type test struct {
		name            string
		sourcePath      string
		mock            func(*fake.MockLocation, <-chan struct{})
		want            am.UploadTransferActivityResult
		wantHeartbeat   string
		wantErr         string
		wantNonRetryErr bool
	}
	for _, tt := range []test{
		{
			name:       "Uploads transfer",
			sourcePath: src,
			mock: func(loc *fake.MockLocation, heartbeat <-chan struct{}) {
				loc.EXPECT().
					Copy(mockutil.Context(), src, gomock.Any()).
					DoAndReturn(func(_ context.Context, _ string, progress io.Writer) (string, error) {
						if _, err := progress.Write([]byte("Testing")); err != nil {
							return "", err
						}
						<-heartbeat
						_, err := progress.Write([]byte(" 1-2-3!"))
						return "/transfer_dir/transfer", err
					})
			},
			want: am.UploadTransferActivityResult{
				BytesCopied:        14,
				RemoteFullPath:     "/transfer_dir/transfer",
				RemoteRelativePath: "transfer",
			},
			wantHeartbeat: "Uploaded 7 bytes of 14.",
		},
		{
			name:       "Errors when local file can't be read",
			sourcePath: td.Join("missing"),
			wantErr:    errPrefix + fmt.Sprintf("stat %s: no such file or directory", td.Join("missing")),
		},
		{
			name:       "Retryable error when the connection fails",
			sourcePath: src,
			mock: func(loc *fake.MockLocation, _ <-chan struct{}) {
				loc.EXPECT().
					Copy(mockutil.Context(), src, gomock.Any()).
					Return("", errors.New("connection refused"))
			},
			wantErr: errPrefix + "connection refused",
		},
		{
			name:       "Non-retryable error when authentication fails",
			sourcePath: src,
			mock: func(loc *fake.MockLocation, _ <-chan struct{}) {
				loc.EXPECT().
					Copy(mockutil.Context(), src, gomock.Any()).
					Return("", fmt.Errorf("open: %w: unknown key", transfersource.ErrAuth))
			},
			wantErr:         errPrefix + "open: auth: unknown key",
			wantNonRetryErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ts := &temporalsdk_testsuite.WorkflowTestSuite{}
			env := ts.NewTestActivityEnvironment()

			// The mock upload waits for a heartbeat with its progress.
			heartbeat := make(chan struct{}, 1)
			env.SetOnActivityHeartbeatListener(
				func(_ *temporalsdk_activity.Info, details temporalsdk_converter.EncodedValues) {
					var msg string
					if err := details.Get(&msg); err == nil && msg == tt.wantHeartbeat {
						select {
						case heartbeat <- struct{}{}:
						default:
						}
					}
				},
			)

			loc := fake.NewMockLocation(gomock.NewController(t))
			if tt.mock != nil {
				tt.mock(loc, heartbeat)
			}

			env.RegisterActivityWithOptions(
				am.NewUploadTransferActivity(loc, 2*time.Millisecond).Execute,
				temporalsdk_activity.RegisterOptions{Name: am.UploadTransferActivityName},
			)

			fut, err := env.ExecuteActivity(
				am.UploadTransferActivityName,
				am.UploadTransferActivityParams{SourcePath: tt.sourcePath},
			)
			if tt.wantErr != "" {
				assert.Error(t, err, tt.wantErr)
				assert.Assert(t, temporal.NonRetryableError(err) == tt.wantNonRetryErr)
				return
			}
			assert.NilError(t, err)

			var res am.UploadTransferActivityResult
			assert.NilError(t, fut.Get(&res))
			assert.DeepEqual(t, res, tt.want)
		})
	}
}
