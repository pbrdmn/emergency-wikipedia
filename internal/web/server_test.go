package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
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
		Image: []byte("fake-image-bytes"), ImageMIME: "image/png", ImageAlt: "Test image", ImageSource: "https://commons.wikimedia.org/wiki/File:Test.png", ImageAuthor: "Test Author", ImageLicense: "CC BY-SA 4.0", ImageLicenseURL: "https://creativecommons.org/licenses/by-sa/4.0/",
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

var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func csrfToken(t *testing.T, pageURL string) string {
	t.Helper()
	_, body := get(t, pageURL)
	m := csrfRE.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("no CSRF token found at %s", pageURL)
	}
	return m[1]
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
	for _, path := range []string{"/", "/search?q=world", "/wiki/test-article", "/bookmarks", "/history", "/about", "/healthz", "/export/test-article/md", "/image/1", "/jobs", "/emergency"} {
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
	if !strings.Contains(body, `/image/1`) || !strings.Contains(body, "Test image") || !strings.Contains(body, "image source") || !strings.Contains(body, "Test Author") || !strings.Contains(body, "CC BY-SA 4.0") {
		t.Fatal("article page missing lead image or attribution")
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
	_ = st.DB().QueryRow(`SELECT count(*) FROM bookmark_entries`).Scan(&n)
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
	token := csrfToken(t, ts.URL+"/missing?title=Sydney")
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(ts.URL+"/fetch", url.Values{"title": {"Sydney"}, "csrf": {token}})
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
	token := csrfToken(t, ts.URL+"/missing?title=Fetched")
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader("title=Fetched&csrf="+token))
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
	token := csrfToken(t, ts.URL+"/missing?title=Sydney")
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader("title=Sydney&csrf="+token))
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
	token := csrfToken(t, ts.URL+"/missing?title=Sydney")
	resp, err := http.PostForm(ts.URL+"/fetch", url.Values{"title": {""}, "csrf": {token}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty title status = %d", resp.StatusCode)
	}
	resp, err = http.PostForm(ts.URL+"/fetch", url.Values{"title": {"Sydney"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d", resp.StatusCode)
	}
	resp, err = http.PostForm(ts.URL+"/fetch", url.Values{"title": {"Sydney"}, "csrf": {"wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("invalid csrf status = %d", resp.StatusCode)
	}
}

func TestFetchAllowsNullOriginWithCSRF(t *testing.T) {
	ts, _ := testServer(t, func(context.Context, string) (model.Article, error) {
		return model.Article{Slug: "sandboxed", Title: "Sandboxed"}, nil
	})
	token := csrfToken(t, ts.URL+"/missing?title=Sandboxed")
	form := url.Values{"title": {"Sandboxed"}, "csrf": {token}}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/fetch", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "null")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("valid csrf with null origin status = %d", resp.StatusCode)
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

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

func TestEmergencyPage(t *testing.T) {
	ts, _ := testServer(t, nil)
	code, body := get(t, ts.URL+"/emergency")
	if code != 200 || !strings.Contains(body, "Emergency topics") || !strings.Contains(body, "Call your local emergency number first") {
		t.Fatalf("emergency page: %d %s", code, body)
	}
	if !strings.Contains(body, "Cardiopulmonary resuscitation") {
		t.Fatal("emergency topics missing")
	}
}

func TestJobsPageAndFooter(t *testing.T) {
	ts, st := testServer(t, nil)
	ctx := context.Background()
	ed, err := st.LatestEdition(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateJob(ctx, ed.ID, "fetch_links", 1, []string{"Missing Target"}); err != nil {
		t.Fatal(err)
	}
	code, body := get(t, ts.URL+"/jobs")
	if code != 200 || !strings.Contains(body, "Fetch linked articles") || !strings.Contains(body, "Test Article") {
		t.Fatalf("jobs page: %d %s", code, body)
	}
	_, home := get(t, ts.URL+"/")
	if !strings.Contains(home, "!W") {
		t.Fatal("brand mark is not !W")
	}
	if !strings.Contains(home, `href="/jobs"`) || !strings.Contains(home, "1 jobs") {
		t.Fatalf("footer missing jobs count/link:\n%s", home)
	}
}

type fakeJobs struct {
	job     model.Job
	deleted bool
	resumed bool
}

func (f *fakeJobs) StartFetchLinks(context.Context, int64, int) (model.Job, error) {
	return f.job, nil
}
func (f *fakeJobs) StartFetchTitles(context.Context, int64, string, []string) (model.Job, error) {
	return f.job, nil
}
func (f *fakeJobs) GetJob(context.Context, int64) (model.Job, error) { return f.job, nil }
func (f *fakeJobs) DeleteJob(context.Context, int64) error {
	f.deleted = true
	return nil
}
func (f *fakeJobs) ResumeJob(context.Context, int64) (model.Job, error) {
	f.resumed = true
	f.job.Status = "queued"
	return f.job, nil
}

func TestJobControlsAndPages(t *testing.T) {
	jm := &fakeJobs{job: model.Job{
		ID: 42, Kind: "fetch_links", SourceID: 1, Status: "interrupted",
		Total: 10, Done: 3, CreatedAt: time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339),
		UpdatedAt: time.Now().Add(-4 * time.Minute).UTC().Format(time.RFC3339),
	}}
	ts, st := testServer(t, nil, jm)
	ed, err := st.LatestEdition(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateJob(context.Background(), ed.ID, "fetch_links", 1, []string{"Missing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateJob(context.Background(), job.ID, "interrupted", 3, 0, "service restarted"); err != nil {
		t.Fatal(err)
	}
	token := csrfToken(t, ts.URL+"/wiki/test-article")
	_, jobsBody := get(t, ts.URL+"/jobs")
	if !strings.Contains(jobsBody, "Fetch linked articles") || !strings.Contains(jobsBody, "Resume") || !strings.Contains(jobsBody, "Remove job") {
		t.Fatalf("jobs page missing actions:\n%s", jobsBody)
	}
	_, articleBody := get(t, ts.URL+"/wiki/test-article")
	if !strings.Contains(articleBody, `name="csrf"`) || !strings.Contains(articleBody, "Fetch missing links") {
		t.Fatal("article page missing CSRF fetch-links form")
	}

	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(ts.URL+"/jobs/42/resume", url.Values{"csrf": {token}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || !jm.resumed {
		t.Fatalf("resume status=%d resumed=%v", resp.StatusCode, jm.resumed)
	}
	resp, err = client.PostForm(ts.URL+"/jobs/42/delete", url.Values{"csrf": {token}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || !jm.deleted {
		t.Fatalf("delete status=%d deleted=%v", resp.StatusCode, jm.deleted)
	}
}

func TestJobTimingAndStale(t *testing.T) {
	job := model.Job{
		Status:    "running",
		Total:     20,
		Done:      10,
		CreatedAt: time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339),
		UpdatedAt: time.Now().Add(-4 * time.Minute).UTC().Format(time.RFC3339),
	}
	ago, rate, eta := jobTiming(job)
	if ago == "" || rate == "" || eta == "" {
		t.Fatalf("timing incomplete: %q %q %q", ago, rate, eta)
	}
	if !staleJob(job) {
		t.Fatal("4-minute-old running job should be stale")
	}
}

func TestAuthToken(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(library.New(st, "en"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.token = "secret"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", resp.StatusCode)
	}
	resp, err = client.Get(ts.URL + "/?token=secret")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/stats", nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer status = %d", resp.StatusCode)
	}
	// Static and PWA assets stay public.
	code, _ := get(t, ts.URL+"/static/style.css")
	if code != 200 {
		t.Fatalf("static status = %d", code)
	}
}

func TestPWARoutesAndStats(t *testing.T) {
	ts, _ := testServer(t, nil)
	for _, u := range []string{"/manifest.webmanifest", "/sw.js", "/api/stats"} {
		code, body := get(t, ts.URL+u)
		if code != 200 {
			t.Errorf("%s status = %d", u, code)
		}
		if u == "/manifest.webmanifest" && !strings.Contains(body, "Emergency Wikipedia") {
			t.Error("manifest missing name")
		}
		if u == "/api/stats" && !strings.Contains(body, `"articles"`) {
			t.Error("stats JSON missing articles")
		}
		if u == "/sw.js" && !strings.Contains(body, "offline.html") {
			t.Error("service worker missing offline fallback")
		}
	}
}

func TestWebBookmarkTree(t *testing.T) {
	ts, st := testServer(t, nil)
	var articleID int64
	if err := st.DB().QueryRow(`SELECT id FROM articles LIMIT 1`).Scan(&articleID); err != nil {
		t.Fatal(err)
	}
	token := csrfToken(t, ts.URL+"/wiki/test-article")
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := client.PostForm(ts.URL+"/bookmarks/add", url.Values{
		"article_id": {strconv.FormatInt(articleID, 10)},
		"folder":     {"Emergency/CPR"},
		"note":       {"check this"},
		"csrf":       {token},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add status = %d", resp.StatusCode)
	}

	code, body := get(t, ts.URL+"/bookmarks")
	if code != 200 || !strings.Contains(body, "Emergency") || !strings.Contains(body, "CPR") ||
		!strings.Contains(body, "Test Article") || !strings.Contains(body, "Export Markdown") {
		t.Fatalf("bookmark tree: %d %s", code, body)
	}
	code, body = get(t, ts.URL+"/bookmarks?q=CPR")
	if code != 200 || !strings.Contains(body, "Test Article") {
		t.Fatalf("bookmark search: %d %s", code, body)
	}
	code, body = get(t, ts.URL+"/bookmarks?q=no-such-bookmark")
	if code != 200 || strings.Contains(body, "Test Article") {
		t.Fatalf("bookmark search should hide non-matches: %d %s", code, body)
	}

	resp, err = client.PostForm(ts.URL+"/bookmarks/folders", url.Values{
		"parent_id": {"0"}, "name": {"Survival"}, "csrf": {token},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create folder status = %d", resp.StatusCode)
	}
	_, body = get(t, ts.URL+"/bookmarks")
	if !strings.Contains(body, "Survival") {
		t.Fatalf("created folder missing: %s", body)
	}

	var entryID, survivalID int64
	if err := st.DB().QueryRow(`SELECT id FROM bookmark_entries LIMIT 1`).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT id FROM bookmark_folders WHERE name='Survival'`).Scan(&survivalID); err != nil {
		t.Fatal(err)
	}
	resp, err = client.PostForm(ts.URL+"/bookmarks/entries/"+itoa(entryID)+"/move", url.Values{
		"folder_id": {strconv.FormatInt(survivalID, 10)}, "csrf": {token},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("move entry status = %d", resp.StatusCode)
	}
	var folderID int64
	if err := st.DB().QueryRow(`SELECT folder_id FROM bookmark_entries WHERE id=?`, entryID).Scan(&folderID); err != nil || folderID != survivalID {
		t.Fatalf("entry move: folder=%d err=%v", folderID, err)
	}

	resp, err = client.PostForm(ts.URL+"/bookmarks/entries/"+itoa(entryID)+"/remove", url.Values{"csrf": {token}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var n int
	_ = st.DB().QueryRow(`SELECT count(*) FROM bookmark_entries`).Scan(&n)
	if n != 0 {
		t.Fatalf("entry remove left %d entries", n)
	}

	resp, err = client.Get(ts.URL + "/collections")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "/bookmarks" {
		t.Fatalf("legacy collections redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestEmergencyFetchButton(t *testing.T) {
	jm := &fakeJobs{job: model.Job{ID: 77, Kind: "refresh_titles", Status: "queued", Total: 50}}
	ts, _ := testServer(t, nil, jm)
	_, body := get(t, ts.URL+"/emergency")
	if !strings.Contains(body, "Fetch/update all emergency topics") || !strings.Contains(body, "/emergency/fetch") {
		t.Fatalf("emergency page missing fetch button:\n%s", body)
	}
	token := csrfToken(t, ts.URL+"/emergency")
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(ts.URL+"/emergency/fetch", url.Values{"csrf": {token}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/jobs/77" {
		t.Fatalf("fetch status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
}
