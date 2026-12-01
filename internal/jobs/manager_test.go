package jobs

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"testing"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

func TestFetchLinksJob(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	source := &model.Article{
		EditionID: ed.ID, Title: "Source", Slug: "source",
		HTML: `<div class="mw-parser-output"><p><a href="/missing?title=Target">Target</a></p></div>`,
		Text: "Target", Summary: "Target", WordCount: 1, Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	id, err := st.UpsertArticle(ctx, ed.ID, source, []model.Link{{TargetTitle: "Target", Anchor: "Target"}})
	if err != nil {
		t.Fatal(err)
	}
	fetchCalls := 0
	fetch := func(ctx context.Context, title string) (model.Article, error) {
		fetchCalls++
		if fetchCalls == 1 {
			return model.Article{}, errors.New("database is locked (5)")
		}
		a := &model.Article{
			EditionID: ed.ID, Title: title, Slug: store.Slugify(title),
			HTML: `<div class="mw-parser-output"><p>Fetched.</p></div>`,
			Text: "Fetched.", Summary: "Fetched.", WordCount: 1, Active: true,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
		}
		_, err := st.UpsertArticle(ctx, ed.ID, a, nil)
		return *a, err
	}
	mgr := New(st, fetch, log.Default())
	job, err := mgr.StartFetchLinks(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j, err := mgr.GetJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == "done" || j.Status == "failed" {
			if j.Status != "done" || j.Done != 1 || j.Failed != 0 {
				t.Fatalf("unexpected job: %#v", j)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	links, err := st.OutgoingLinks(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].TargetID == 0 {
		t.Fatalf("link was not resolved: %#v", links)
	}
	if fetchCalls != 2 {
		t.Fatalf("expected one SQLITE_BUSY retry, got %d fetch calls", fetchCalls)
	}
}

func TestDeleteJob(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "delete.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	job, err := st.CreateJob(ctx, ed.ID, "fetch_links", 1, []string{"X"})
	if err != nil {
		t.Fatal(err)
	}
	mgr := New(st, func(context.Context, string) (model.Article, error) { return model.Article{}, nil }, log.Default())
	if err := mgr.DeleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetJob(ctx, job.ID); err == nil {
		t.Fatal("job was not deleted")
	}
}

func TestResumeInterrupted(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "resume.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	source := &model.Article{EditionID: ed.ID, Title: "Source", Slug: "source",
		HTML: `<div class="mw-parser-output"><p>Source</p></div>`, Text: "Source", Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	sid, _ := st.UpsertArticle(ctx, ed.ID, source, []model.Link{{TargetTitle: "Target"}})
	job, err := st.CreateJob(ctx, ed.ID, "fetch_links", sid, []string{"Target"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateJob(ctx, job.ID, "interrupted", 0, 0, "restart"); err != nil {
		t.Fatal(err)
	}
	fetch := func(ctx context.Context, title string) (model.Article, error) {
		a := &model.Article{EditionID: ed.ID, Title: title, Slug: store.Slugify(title),
			HTML: `<div class="mw-parser-output"><p>Fetched</p></div>`, Text: "Fetched", Active: true,
			FetchedAt: time.Now().UTC().Format(time.RFC3339)}
		_, err := st.UpsertArticle(ctx, ed.ID, a, nil)
		return *a, err
	}
	mgr := New(st, fetch, log.Default())
	if n := mgr.ResumeInterrupted(ctx); n != 1 {
		t.Fatalf("resumed %d jobs, want 1", n)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j, err := st.GetJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == "done" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("resumed job did not finish")
}
