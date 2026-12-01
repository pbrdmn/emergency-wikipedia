// Package jobs runs background ingestion jobs and records their progress in
// SQLite so web and terminal clients can poll them.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

var ErrNoMissingLinks = errors.New("no missing links")

type FetchFunc func(context.Context, string) (model.Article, error)

type Manager struct {
	store  *store.Store
	fetch  FetchFunc
	logger *log.Logger

	mu     sync.Mutex
	active map[int64]context.CancelFunc
	sem    chan struct{}
}

func New(st *store.Store, fetch FetchFunc, logger *log.Logger) *Manager {
	if logger == nil {
		logger = log.Default()
	}
	m := &Manager{store: st, fetch: fetch, logger: logger, active: make(map[int64]context.CancelFunc), sem: make(chan struct{}, 1)}
	_, _ = st.MarkStaleJobs(context.Background(), time.Now().Add(-3*time.Minute))
	return m
}

func (m *Manager) GetJob(ctx context.Context, id int64) (model.Job, error) {
	return m.store.GetJob(ctx, id)
}

// StartFetchLinks creates a background job for missing outbound links from an
// article. limit <= 0 means all missing links.
func (m *Manager) StartFetchLinks(ctx context.Context, articleID int64, limit int) (model.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, err := m.store.RunningJobFor(ctx, articleID, "fetch_links"); err == nil {
		return existing, nil
	}
	article, err := m.store.GetArticleByID(ctx, articleID)
	if err != nil {
		return model.Job{}, err
	}
	links, err := m.store.OutgoingLinks(ctx, articleID)
	if err != nil {
		return model.Job{}, err
	}
	seen := make(map[string]bool)
	var titles []string
	for _, l := range links {
		if l.TargetID > 0 || strings.TrimSpace(l.TargetTitle) == "" {
			continue
		}
		key := strings.ToLower(l.TargetTitle)
		if seen[key] {
			continue
		}
		seen[key] = true
		titles = append(titles, l.TargetTitle)
	}
	if limit > 0 && len(titles) > limit {
		titles = titles[:limit]
	}
	if len(titles) == 0 {
		return model.Job{}, ErrNoMissingLinks
	}
	job, err := m.store.CreateJob(ctx, article.EditionID, "fetch_links", articleID, titles)
	if err != nil {
		return model.Job{}, err
	}
	m.logger.Printf("job %d: fetch_links start article=%q total=%d", job.ID, article.Title, job.Total)
	m.launchLocked(job, article.Title, 0)
	return job, nil
}

// DeleteJob cancels an active worker (if any) and deletes the job row.
func (m *Manager) DeleteJob(ctx context.Context, id int64) error {
	m.mu.Lock()
	if cancel, ok := m.active[id]; ok {
		cancel()
		delete(m.active, id)
	}
	m.mu.Unlock()
	return m.store.DeleteJob(ctx, id)
}

// ResumeJob restarts an interrupted or failed job from its last completed
// payload index.
func (m *Manager) ResumeJob(ctx context.Context, id int64) (model.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, err := m.store.GetJob(ctx, id)
	if err != nil {
		return job, err
	}
	if job.Status == "running" || job.Status == "queued" {
		return job, nil
	}
	if job.Kind != "fetch_links" && job.Kind != "refresh_titles" {
		return job, fmt.Errorf("cannot resume job kind %q", job.Kind)
	}
	if job.Done >= job.Total {
		return job, fmt.Errorf("job is already complete")
	}
	if _, ok := m.active[id]; ok {
		return job, fmt.Errorf("job is already active")
	}
	_ = m.store.UpdateJob(ctx, id, "queued", job.Done, job.Failed, "")
	job.Status = "queued"
	job.Error = ""
	articleTitle := ""
	if article, err := m.store.GetArticleByID(ctx, job.SourceID); err == nil {
		articleTitle = article.Title
	}
	m.logger.Printf("job %d: resume fetch_links article=%q start=%d/%d", job.ID, articleTitle, job.Done, job.Total)
	m.launchLocked(job, articleTitle, job.Done)
	return job, nil
}

// ResumeInterrupted restarts interrupted jobs from persisted progress.
func (m *Manager) ResumeInterrupted(ctx context.Context) int {
	jobs, err := m.store.RecentJobs(ctx, 100)
	if err != nil {
		return 0
	}
	n := 0
	for _, job := range jobs {
		if job.Status != "interrupted" || job.Kind != "fetch_links" {
			continue
		}
		if _, err := m.ResumeJob(ctx, job.ID); err == nil {
			n++
		}
	}
	return n
}

func (m *Manager) launchLocked(job model.Job, articleTitle string, start int) {
	ctx, cancel := context.WithCancel(context.Background())
	m.active[job.ID] = cancel
	go m.run(ctx, job, articleTitle, start)
}

// StartFetchTitles starts a background job for a curated list of titles.
// kind "refresh_titles" re-fetches existing articles; otherwise cached titles
// are skipped.
func (m *Manager) StartFetchTitles(ctx context.Context, editionID int64, kind string, titles []string) (model.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]bool)
	var clean []string
	for _, title := range titles {
		title = strings.TrimSpace(title)
		if title == "" || seen[strings.ToLower(title)] {
			continue
		}
		seen[strings.ToLower(title)] = true
		clean = append(clean, title)
	}
	if len(clean) == 0 {
		return model.Job{}, ErrNoMissingLinks
	}
	job, err := m.store.CreateJob(ctx, editionID, kind, 0, clean)
	if err != nil {
		return model.Job{}, err
	}
	m.logger.Printf("job %d: %s start titles=%d", job.ID, kind, job.Total)
	m.launchLocked(job, "curated topics", 0)
	return job, nil
}

func (m *Manager) run(parent context.Context, job model.Job, articleTitle string, start int) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Hour)
	defer cancel()
	defer func() {
		m.mu.Lock()
		delete(m.active, job.ID)
		m.mu.Unlock()
	}()
	// Serialize network ingestion so multiple jobs do not compete for the API
	// rate limit or SQLite writer.
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case m.sem <- struct{}{}:
			goto acquired
		case <-ctx.Done():
			_ = m.store.UpdateJob(context.Background(), job.ID, "interrupted", job.Done, job.Failed, ctx.Err().Error())
			return
		case <-ticker.C:
			_ = m.store.UpdateJob(ctx, job.ID, "queued", job.Done, job.Failed, "")
		}
	}
acquired:
	defer func() { <-m.sem }()
	titles := m.store.JobTitles(job)
	if start < 0 {
		start = 0
	}
	if start > len(titles) {
		start = len(titles)
	}
	_ = m.store.UpdateJob(ctx, job.ID, "running", start, 0, "")
	done, failed := start, job.Failed
	for _, title := range titles[start:] {
		if ctx.Err() != nil {
			break
		}
		if job.Kind != "refresh_titles" {
			if _, err := m.store.GetArticleByTitle(ctx, title); err == nil {
				done++
				_ = m.store.UpdateJob(ctx, job.ID, "running", done, failed, "")
				continue
			}
		}
		var fetchErr error
		for attempt := 1; attempt <= 3; attempt++ {
			_, fetchErr = m.fetch(ctx, title)
			if fetchErr == nil || !store.IsBusyError(fetchErr) {
				break
			}
			m.logger.Printf("job %d: retry %q after SQLITE_BUSY (%d/3)", job.ID, title, attempt)
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
			}
		}
		if fetchErr != nil {
			failed++
			m.logger.Printf("job %d: failed %q: %v", job.ID, title, fetchErr)
		} else {
			done++
		}
		_ = m.store.UpdateJob(ctx, job.ID, "running", done, failed, "")
	}
	_, linkErr := m.store.ResolveLinks(ctx, job.EditionID)
	_ = m.store.RefreshEditionCounts(ctx, job.EditionID)
	status := "done"
	errMsg := ""
	if ctx.Err() != nil {
		status = "failed"
		errMsg = ctx.Err().Error()
	} else if linkErr != nil {
		status = "failed"
		errMsg = linkErr.Error()
	}
	_ = m.store.UpdateJob(context.Background(), job.ID, status, done, failed, errMsg)
	m.logger.Printf("job %d: %s article=%q done=%d failed=%d", job.ID, status, articleTitle, done, failed)
}
