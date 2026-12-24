package formatworker

import (
	"context"
	"errors"
	"time"

	"github.com/aittacms/services/services/media-api/internal/media"
)

type Worker struct {
	Repo     media.Repository
	Renderer ImageRenderer
	Owner    string
	Lease    time.Duration
	Now      func() time.Time
}

func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	if w.Repo == nil {
		return false, errors.New("format worker repository is required")
	}
	now := time.Now().UTC()
	if w.Now != nil {
		now = w.Now().UTC()
	}
	lease := w.Lease
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	job, err := w.Repo.ClaimFormatJob(ctx, w.Owner, now, now.Add(lease))
	if errors.Is(err, media.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	completion, renderErr := w.Renderer.Render(ctx, job)
	if renderErr != nil {
		_ = w.Repo.FailFormatJob(ctx, job, renderErr.Error(), now)
		return true, nil
	}
	if err := w.Repo.CompleteFormatJob(ctx, job, completion, now); err != nil {
		return false, err
	}
	return true, nil
}
