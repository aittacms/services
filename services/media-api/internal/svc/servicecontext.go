package svc

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/zeromicro/go-zero/core/logx"

	"github.com/aittacms/services/services/media-api/internal/access"
	"github.com/aittacms/services/services/media-api/internal/config"
	"github.com/aittacms/services/services/media-api/internal/formatworker"
	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/media"
	"github.com/aittacms/services/services/media-api/internal/repository"
	"github.com/aittacms/services/services/media-api/internal/storage"
)

type ServiceContext struct {
	Config       config.Config
	Access       access.Pipeline
	Driver       storage.Driver
	LocalEngine  *localstore.Engine
	Repo         media.Repository
	Media        *media.Service
	FormatWorker *formatworker.Worker

	mu          sync.RWMutex
	purgeState  WorkerStats
	formatState WorkerStats
	gcState     WorkerStats

	stopWorkers context.CancelFunc
	doneCh      chan struct{}
	closeRepo   func() error
}

type WorkerStats struct {
	Processed uint64
	Errors    uint64
	LastRunAt time.Time
}

type Readiness struct {
	Ready    bool
	Storage  bool
	Postgres bool
	Auth     bool
}

func NewServiceContext(c config.Config) (*ServiceContext, error) {
	c.Normalize()
	if err := c.Formats.Validate(); err != nil {
		return nil, fmt.Errorf("validate formats: %w", err)
	}
	if err := c.CustomFields.Validate(); err != nil {
		return nil, fmt.Errorf("validate custom fields: %w", err)
	}
	if err := c.CORS.Validate(); err != nil {
		return nil, fmt.Errorf("validate cors: %w", err)
	}
	if err := c.Access.NormalizeCredential(); err != nil {
		return nil, fmt.Errorf("normalize access credential: %w", err)
	}
	if err := c.ValidateStandaloneSecurity(); err != nil {
		return nil, err
	}
	accessPipeline, err := c.Access.Runtime()
	if err != nil {
		return nil, fmt.Errorf("initialize access pipeline: %w", err)
	}

	signingSeed := sha256.Sum256([]byte("media-api/localstore-signing/v1\x00" + strings.ToLower(strings.TrimSpace(c.Access.ApiKeySHA256))))
	drv, localEng, err := c.Storage.BuildDriver(signingSeed[:])
	if err != nil {
		return nil, fmt.Errorf("initialize storage driver: %w", err)
	}
	if drv.Provider() == storage.ProviderLocal && localEng != nil {
		accessPipeline.PublicPrefixes = []string{localstore.ObjectsRoutePrefix, localEng.PublicPath()}
	}

	var repo media.Repository
	var closeRepo func() error
	if c.Postgres.Enabled() {
		pgRepo, pgErr := repository.NewPostgresRepository(context.Background(), c.Postgres.DSN)
		if pgErr != nil {
			return nil, fmt.Errorf("initialize postgres repository: %w", pgErr)
		}
		repo = pgRepo
		closeRepo = pgRepo.Close
	}

	return newServiceContextWithDeps(c, accessPipeline, drv, localEng, repo, closeRepo)
}

func NewServiceContextWithRepo(c config.Config, accessPipeline access.Pipeline, drv storage.Driver, localEng *localstore.Engine, repo media.Repository) (*ServiceContext, error) {
	return newServiceContextWithDeps(c, accessPipeline, drv, localEng, repo, nil)
}

func newServiceContextWithDeps(c config.Config, accessPipeline access.Pipeline, drv storage.Driver, localEng *localstore.Engine, repo media.Repository, closeRepo func() error) (*ServiceContext, error) {
	for _, w := range c.Upload.SecurityWarnings() {
		logx.Errorw("dangerous upload file type enabled",
			logx.Field("event.name", "security.upload_policy.warning"),
			logx.Field("warning", w),
		)
	}

	ctx := &ServiceContext{
		Config:      c,
		Access:      accessPipeline,
		Driver:      drv,
		LocalEngine: localEng,
		Repo:        repo,
		closeRepo:   closeRepo,
	}
	if repo != nil && drv != nil {
		mediaSvc, err := media.NewService(repo, drv, c)
		if err != nil {
			return nil, err
		}
		ctx.Media = mediaSvc
		ctx.FormatWorker = &formatworker.Worker{
			Repo:  repo,
			Owner: "service:media-api/format",
			Lease: 2 * time.Minute,
			Renderer: formatworker.ImageRenderer{
				Driver:         drv,
				Policies:       mediaSvc.FormatPolicies(),
				MaxPixels:      50_000_000,
				MaxSourceBytes: c.Upload.MaxFileSizeBytes,
			},
		}
	}
	return ctx, nil
}

func (s *ServiceContext) StartWorkers() {
	if s == nil || s.Media == nil || s.stopWorkers != nil {
		return
	}
	workerCtx, cancel := context.WithCancel(context.Background())
	s.stopWorkers = cancel
	s.doneCh = make(chan struct{})
	go func() {
		defer close(s.doneCh)
		formatTicker := time.NewTicker(250 * time.Millisecond)
		purgeTicker := time.NewTicker(250 * time.Millisecond)
		gcTicker := time.NewTicker(5 * time.Second)
		defer formatTicker.Stop()
		defer purgeTicker.Stop()
		defer gcTicker.Stop()

		for {
			select {
			case <-workerCtx.Done():
				return
			case <-formatTicker.C:
				s.pollFormats(workerCtx)
			case <-purgeTicker.C:
				s.pollPurges(workerCtx)
			case <-gcTicker.C:
				s.pollUploadGC(workerCtx)
			}
		}
	}()
}

func (s *ServiceContext) pollFormats(ctx context.Context) {
	if s.FormatWorker == nil {
		return
	}
	for i := 0; i < 8; i++ {
		worked, err := s.FormatWorker.RunOnce(ctx)
		s.mu.Lock()
		s.formatState.LastRunAt = time.Now().UTC()
		if worked {
			s.formatState.Processed++
		}
		if err != nil {
			s.formatState.Errors++
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("format worker error: %v", err)
			return
		}
		if !worked {
			return
		}
	}
}

func (s *ServiceContext) pollPurges(ctx context.Context) {
	if s.Media == nil {
		return
	}
	for i := 0; i < 8; i++ {
		worked, err := s.Media.RunPurgeOnce(ctx, "service:media-api/purge")
		s.mu.Lock()
		s.purgeState.LastRunAt = time.Now().UTC()
		if worked {
			s.purgeState.Processed++
		}
		if err != nil {
			s.purgeState.Errors++
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("purge worker error: %v", err)
			return
		}
		if !worked {
			return
		}
	}
}

func (s *ServiceContext) pollUploadGC(ctx context.Context) {
	if s.Media == nil {
		return
	}
	for i := 0; i < 8; i++ {
		worked, err := s.Media.RunUploadGCOnce(ctx)
		s.mu.Lock()
		s.gcState.LastRunAt = time.Now().UTC()
		if worked {
			s.gcState.Processed++
		}
		if err != nil {
			s.gcState.Errors++
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("upload gc error: %v", err)
			return
		}
		if !worked {
			return
		}
	}
}

func (s *ServiceContext) FormatStats() WorkerStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.formatState
}

func (s *ServiceContext) PurgeStats() WorkerStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.purgeState
}

func (s *ServiceContext) Readiness(ctx context.Context) Readiness {
	if s == nil {
		return Readiness{}
	}
	r := Readiness{
		Storage: s.Driver != nil,
		Auth:    s.Access.Verifier != (access.APIKeyVerifier{}),
	}
	if s.Repo != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		r.Postgres = s.Repo.Ping(probeCtx) == nil
	}
	r.Ready = r.Storage && r.Postgres && r.Auth
	return r
}

func (s *ServiceContext) Close() error {
	if s == nil {
		return nil
	}
	if s.stopWorkers != nil {
		s.stopWorkers()
		s.stopWorkers = nil
	}
	if s.doneCh != nil {
		<-s.doneCh
		s.doneCh = nil
	}
	if s.closeRepo != nil {
		return s.closeRepo()
	}
	return nil
}
