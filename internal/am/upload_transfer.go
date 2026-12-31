package am

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	temporal_tools "go.artefactual.dev/tools/temporal"
	temporalsdk_activity "go.temporal.io/sdk/activity"

	"github.com/artefactual-sdps/enduro/internal/transfersource"
)

const UploadTransferActivityName = "UploadTransferActivity"

type UploadTransferActivityParams struct {
	// Local path of the source file.
	SourcePath string
}

type UploadTransferActivityResult struct {
	// Bytes copied to the transfer source location.
	BytesCopied int64
	// Full path of the destination file or directory in the location.
	RemoteFullPath string
	// Path of the destination file or directory relative to the root of the
	// location.
	RemoteRelativePath string
}

// UploadTransferActivity uploads a transfer to the transfer source location,
// and sends a periodic Temporal Heartbeat at the given heartRate.
type UploadTransferActivity struct {
	location  transfersource.Location
	heartRate time.Duration
}

// NewUploadTransferActivity initializes and returns a new
// UploadTransferActivity.
func NewUploadTransferActivity(location transfersource.Location, heartRate time.Duration) *UploadTransferActivity {
	return &UploadTransferActivity{
		location:  location,
		heartRate: heartRate,
	}
}

// Execute copies the source transfer to the transfer source location.
func (a *UploadTransferActivity) Execute(
	ctx context.Context,
	params *UploadTransferActivityParams,
) (*UploadTransferActivityResult, error) {
	logger := temporal_tools.GetLogger(ctx)
	logger.V(1).Info("Execute UploadTransferActivity", "SourcePath", params.SourcePath)

	size, err := totalSize(params.SourcePath)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", UploadTransferActivityName, err)
	}

	type result struct {
		path string
		err  error
	}
	var progress byteCounter
	done := make(chan result, 1)
	go func() {
		path, err := a.location.Copy(ctx, params.SourcePath, &progress)
		done <- result{path: path, err: err}
	}()

	ticker := time.NewTicker(a.heartRate)
	defer ticker.Stop()

	// Block (with a heartbeat) until ctx is cancelled, the upload is done, or
	// it stops with an error.
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case res := <-done:
			if res.err != nil {
				return nil, uploadError(res.err)
			}
			return &UploadTransferActivityResult{
				BytesCopied:        progress.Load(),
				RemoteFullPath:     res.path,
				RemoteRelativePath: filepath.Base(params.SourcePath),
			}, nil
		case <-ticker.C:
			temporalsdk_activity.RecordHeartbeat(ctx,
				fmt.Sprintf("Uploaded %d bytes of %d.", progress.Load(), size),
			)
		}
	}
}

// byteCounter counts the bytes written to it.
type byteCounter struct {
	atomic.Int64
}

// Write implements the io.Writer interface.
func (c *byteCounter) Write(p []byte) (int, error) {
	c.Add(int64(len(p)))
	return len(p), nil
}

// totalSize returns the size of the file at path, or the total size of the files
// it contains when path is a directory.
func totalSize(path string) (int64, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}

	var size int64
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		size += info.Size()
		return nil
	})

	return size, err
}

func uploadError(err error) error {
	e := fmt.Errorf("%s: %v", UploadTransferActivityName, err)
	if errors.Is(err, transfersource.ErrAuth) {
		return temporal_tools.NewNonRetryableError(e)
	}
	return e
}
