package web

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/library"
	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

func testServer(t *testing.T, fetcher Fetcher, managers ...JobManager) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ed, err := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	a := &model.Article{
		EditionID: ed.ID, PageID: 1, Title: "Test Article", Slug: "test-article",
		RevisionID: 7, SourceURL: "https://en.wikipedia.org/wiki/Test_Article",
		HTML: `<div class="mw-parser-output"><p>Hello offline world.</p><h2 id="section">Section</h2><p>More text.</p></div>`,
		Text: "Hello offline world.\nSection\nMore text.", Summary: "Hello offline world.", WordCount: 6,
		FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
		Image: []byte("fake-image-bytes"), ImageMIME: "image/png", ImageAlt: "Test image",
	}
	if _, err := st.UpsertArticle(ctx, ed.ID, a, []model.Link{{TargetTitle: "Missing Target", Anchor: "missing"}}); err != nil {
		t.Fatal(err)
	}
	_ = st.RefreshEditionCounts(ctx, ed.ID)
	_ = st.SetEditionStatus(ctx, ed.ID, "ready")
	var mgr JobManager
	if len(managers) > 0 {
		mgr = managers[0]
	}
	srv, err := New(library.New(st, "en"), fetcher, mgr)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return ts, st
}

func get(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPages(t *testing.T) {
	ts, _ := testServer(t, nil)
	for _, path := range []string{"/", "/search?q=world", "/wiki/test-article", "/bookmarks", "/history", "/about", "/healthz", "/export/test-article/md", "/image/1"} {
		code, body := get(t, ts.URL+path)
		if code != 200 {
			t.Errorf("%s: status %d: %s", path, code, body)
		}
	}
	code, body := get(t, ts.URL+"/wiki/test-article")
	if code != 200 || !strings.Contains(body, "Hello offline world.") {
		t.Fatalf("article page missing content: %d %s", code, body)
	}
	if !strings.Contains(body, "/wiki/test-article") && !strings.Contains(body, "Test Article") {
		t.Fatal("article page missing title")
	}
	if !strings.Contains(body, `/image/1`) || !strings.Contains(body, "Test image") {
		t.Fatal("article page missing lead image")
	}
}

func TestSearchUsesHTMXPartial(t *testing.T) {
	ts, _ := testServer(t, nil)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/search?q=offline", nil)
	req.Header.Set("HX-Request", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Test Article") {
		t.Fatalf("unexpected partial: %d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), "<html") {
		t.Fatal("partial response contains a full document")
	}
}

func TestMissingRedirects(t *testing.T) {
	ts, _ := testServer(t, nil)
	u := ts.URL + "/missing?title=" + url.QueryEscape("Test Article")
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if resp.Header.Get("Location") != "/wiki/test-article" {
		t.Fatalf("location = %q", resp.Header.Get("Location"))
	}
}

func TestBookmarkToggle(t *testing.T) {
	ts, st := testServer(t, nil)
	var id int64
	if err := st.DB().QueryRow(`SELECT id FROM articles LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/bookmarks/"+itoa(id), "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Bookmarked") {
		t.Fatalf("unexpected response: %d %s", resp.StatusCode, b)
	}
	var n int
	_ = st.DB().QueryRow(`SELECT count(*) FROM bookmarks`).Scan(&n)
	if n != 1 {
		t.Fatalf("bookmarks = %d", n)
	}
}

func TestFetchMissingArticle(t *testing.T) {
	var st *store.Store
	fetcher := func(ctx context.Context, title string) (model.Article, error) {
		ed, err := st.LatestEdition(ctx)
		if err != nil {
			return model.Article{}, err
		}
		a := &model.Article{
			EditionID: ed.ID, Title: title, Slug: store.Slugify(title),
			HTML: `<div class="mw-parser-output"><p>Fetched article body.</p></div>`,
			Text: "Fetched article body.", Summary: "Fetched article body.", WordCount: 3,
			FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
		}
		id, err := st.UpsertArticle(ctx, ed.ID, a, nil)
		if err != nil {
			return model.Article{}, err
		}
		a.ID = id
		return *a, nil
	}
	ts, st2 := testServer(t, fetcher)
	st = st2
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(ts.URL+"/fetch", url.Values{"title": {"Sydney"}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d: %s", resp.StatusCode, b)
	}
	if resp.Header.Get("Location") != "/wiki/sydney" {
		t.Fatalf("location = %q", resp.Header.Get("Location"))
	}
	code, body := get(t, ts.URL+"/wiki/sydney")
	if code != 200 || !strings.Contains(body, "Fetched article body") {
		t.Fatalf("fetched article page: %d %s", code, body)
	}
}

func TestFetchMissingArticleHTMX(t *testing.T) {
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{Slug: "fetched", Title: "Fetched"}, nil
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader("title=Fetched"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Wiki-Replace") != "/wiki/fetched" {
		t.Fatalf("status=%d replace=%q", resp.StatusCode, resp.Header.Get("X-Wiki-Replace"))
	}
	if resp.Header.Get("HX-Redirect") != "" {
		t.Fatal("fetch should replace history, not push with HX-Redirect")
	}
}

func TestFetchError(t *testing.T) {
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{}, fmt.Errorf("network unavailable")
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader("title=Sydney"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(b), "Could not fetch") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, b)
	}
}

func TestFetchValidation(t *testing.T) {
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{Slug: "x"}, nil
	})
	resp, err := http.PostForm(ts.URL+"/fetch", url.Values{"title": {""}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty title status = %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader("title=Sydney"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d", resp.StatusCode)
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestMissingPageHasFetchFeedback(t *testing.T) {
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{Slug: "x"}, nil
	})
	_, body := get(t, ts.URL+"/missing?title=Sydney")
	for _, want := range []string{"fetch-spinner", "Fetching from Wikipedia", `hx-indicator="#fetch-spinner"`, "hx-disabled-elt"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing page does not contain %q", want)
		}
	}
}

func TestFetchLogging(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{Slug: "logged", Title: "Logged"}, nil
	})
	resp, err := http.PostForm(ts.URL+"/fetch", url.Values{"title": {"Logged"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	out := buf.String()
	if !strings.Contains(out, `fetch: start  "Logged"`) || !strings.Contains(out, `fetch: ok`) {
		t.Fatalf("fetch did not log start/success:\n%s", out)
	}
}

type fakeJobs struct{ job model.Job }

func (f *fakeJobs) StartFetchLinks(context.Context, int64, int) (model.Job, error) {
	return f.job, nil
}
func (f *fakeJobs) GetJob(context.Context, int64) (model.Job, error) { return f.job, nil }

func TestFetchLinksButtonAndJobPages(t *testing.T) {
	jm := &fakeJobs{job: model.Job{ID: 42, Kind: "fetch_links", SourceID: 1, Status: "running", Total: 10, Done: 3}}
	ts, _ := testServer(t, nil, jm)
	_, body := get(t, ts.URL+"/wiki/test-article")
	if !strings.Contains(body, "Fetch missing links") || !strings.Contains(body, "/fetch-links") {
		t.Fatalf("article page missing fetch-links action:\n%s", body)
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(ts.URL+"/fetch-links", url.Values{"article_id": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/jobs/42" {
		t.Fatalf("status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	code, jobBody := get(t, ts.URL+"/jobs/42")
	if code != 200 || !strings.Contains(jobBody, "Fetching linked articles") || !strings.Contains(jobBody, "3 / 10") {
		t.Fatalf("job page: %d %s", code, jobBody)
	}
	code, statusBody := get(t, ts.URL+"/jobs/42/status")
	if code != 200 || !strings.Contains(statusBody, "job-status") || !strings.Contains(statusBody, "30%") {
		t.Fatalf("job status: %d %s", code, statusBody)
	}
}

func TestSameOriginLoopbackAliases(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/fetch-links", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if !sameOrigin(req) {
		t.Fatal("localhost/127.0.0.1 loopback alias should be allowed even when Sec-Fetch-Site says cross-site")
	}
	req.Header.Set("Origin", "https://evil.example")
	if sameOrigin(req) {
		t.Fatal("cross-origin request should be rejected")
	}
}

func TestSameOriginWithoutOrigin(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/fetch-links", nil)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if sameOrigin(req) {
		t.Fatal("cross-site request without Origin should be rejected")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if !sameOrigin(req) {
		t.Fatal("same-origin request without Origin should be allowed")
	}
}
