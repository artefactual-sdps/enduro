package client

import (
	"context"
	"time"

	goastorage "github.com/artefactual-sdps/enduro/internal/api/gen/storage"
	endurodb "github.com/artefactual-sdps/enduro/internal/db"
	"github.com/artefactual-sdps/enduro/internal/storage/persistence/ent/db"
	"github.com/artefactual-sdps/enduro/internal/storage/types"
)

func locationAsGoa(loc *db.Location) *goastorage.Location {
	l := &goastorage.Location{
		Name:        loc.Name,
		Description: &loc.Description,
		Source:      loc.Source.String(),
		Purpose:     loc.Purpose.String(),
		UUID:        loc.UUID,
		CreatedAt:   loc.CreatedAt.Format(time.RFC3339),
	}

	if config, ok := locationConfigAsGoa(loc.Config); ok {
		l.Config = config
	}

	return l
}

func locationConfigAsGoa(config types.LocationConfig) (goastorage.Config, bool) {
	switch c := config.Value.(type) {
	case *types.S3Config:
		return goastorage.NewConfigS3(&goastorage.S3Config{
			Bucket:    c.Bucket,
			Region:    c.Region,
			Endpoint:  &c.Endpoint,
			PathStyle: &c.PathStyle,
			Profile:   &c.Profile,
			Key:       &c.Key,
			Secret:    &c.Secret,
			Token:     &c.Token,
		}), true
	case *types.SFTPConfig:
		return goastorage.NewConfigSftp(&goastorage.SFTPConfig{
			Address:                 c.Address,
			Port:                    &c.Port,
			Username:                c.Username,
			Password:                &c.Password,
			Directory:               c.Directory,
			PrivateKeyPath:          &c.PrivateKeyPath,
			PrivateKeyEnv:           &c.PrivateKeyEnv,
			PrivateKeyPassphraseEnv: &c.PrivateKeyPassphraseEnv,
			KnownHostsPath:          &c.KnownHostsPath,
		}), true
	case *types.AMSSConfig:
		return goastorage.NewConfigAmss(&goastorage.AMSSConfig{
			APIKey:   c.APIKey,
			URL:      c.URL,
			Username: c.Username,
		}), true
	case *types.URLConfig:
		return goastorage.NewConfigURL(&goastorage.URLConfig{
			URL: c.URL,
		}), true
	default:
		return goastorage.Config{}, false
	}
}

func aipAsGoa(ctx context.Context, a *db.AIP) *goastorage.AIP {
	p := &goastorage.AIP{
		Name:      a.Name,
		UUID:      a.AipID,
		Status:    a.Status.String(),
		ObjectKey: a.ObjectKey,
		CreatedAt: a.CreatedAt.Format(time.RFC3339),
	}

	if a.DeletionReportKey != "" {
		p.DeletionReportKey = &a.DeletionReportKey
	}

	// TODO: should we use UUID as the foreign key?
	l, err := a.QueryLocation().Only(ctx)
	if err == nil {
		p.LocationUUID = &l.UUID
	}

	return p
}

func workflowAsGoa(dbw *db.Workflow) *goastorage.AIPWorkflow {
	w := &goastorage.AIPWorkflow{
		UUID:        dbw.UUID,
		TemporalID:  dbw.TemporalID,
		Type:        dbw.Type.String(),
		Status:      dbw.Status.String(),
		StartedAt:   endurodb.FormatOptionalZeroTime(dbw.StartedAt),
		CompletedAt: endurodb.FormatOptionalZeroTime(dbw.CompletedAt),
	}

	if dbw.Edges.Aip != nil {
		w.AipUUID = dbw.Edges.Aip.AipID
	}

	if len(dbw.Edges.Tasks) > 0 {
		for _, dbt := range dbw.Edges.Tasks {
			if dbt != nil {
				dbt.Edges.Workflow = &db.Workflow{UUID: dbw.UUID}
				w.Tasks = append(w.Tasks, taskAsGoa(dbt))
			}
		}
	}

	return w
}

func taskAsGoa(dbt *db.Task) *goastorage.AIPTask {
	t := &goastorage.AIPTask{
		UUID:        dbt.UUID,
		Name:        dbt.Name,
		Status:      dbt.Status.String(),
		StartedAt:   endurodb.FormatOptionalZeroTime(dbt.StartedAt),
		CompletedAt: endurodb.FormatOptionalZeroTime(dbt.CompletedAt),
	}
	if dbt.Note != "" {
		t.Note = &dbt.Note
	}

	if dbt.Edges.Workflow != nil {
		t.WorkflowUUID = dbt.Edges.Workflow.UUID
	}

	return t
}

func convertDBAIP(dba *db.AIP) *types.AIP {
	aip := &types.AIP{
		UUID:              dba.AipID,
		Name:              dba.Name,
		CreatedAt:         dba.CreatedAt,
		ObjectKey:         dba.ObjectKey,
		Status:            dba.Status,
		DeletionReportKey: nil,
	}

	if dba.Edges.Location != nil {
		aip.LocationUUID = new(dba.Edges.Location.UUID)
	}

	if dba.DeletionReportKey != "" {
		aip.DeletionReportKey = new(dba.DeletionReportKey)
	}

	return aip
}
