package am

import (
	"context"
	"fmt"

	temporal_tools "go.artefactual.dev/tools/temporal"

	"github.com/artefactual-sdps/enduro/internal/transfersource"
)

const DeleteTransferActivityName = "DeleteTransferActivity"

type DeleteTransferActivityParams struct {
	// Destination is the path of the transfer relative to the root of the
	// transfer source location.
	Destination string
}

type DeleteTransferActivity struct {
	location transfersource.Location
}

type DeleteTransferActivityResult struct{}

func NewDeleteTransferActivity(location transfersource.Location) *DeleteTransferActivity {
	return &DeleteTransferActivity{location: location}
}

func (a *DeleteTransferActivity) Execute(
	ctx context.Context,
	params *DeleteTransferActivityParams,
) (*DeleteTransferActivityResult, error) {
	logger := temporal_tools.GetLogger(ctx)
	logger.V(1).Info("Execute DeleteTransferActivity",
		"destination", params.Destination,
	)

	err := a.location.Delete(ctx, params.Destination)
	if err != nil {
		return &DeleteTransferActivityResult{}, fmt.Errorf("delete transfer: path: %q: %v", params.Destination, err)
	}

	return &DeleteTransferActivityResult{}, nil
}
