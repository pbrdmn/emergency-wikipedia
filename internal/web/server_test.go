package web

import (
	"context"
	"io"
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

func testServer(t *testing.T) (*httptest.Server, *store.Store) {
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
	if _, err := st.UpsertArticle(ctx, ed.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	_ = st.RefreshEditionCounts(ctx, ed.ID)
	_ = st.SetEditionStatus(ctx, ed.ID, "ready")
	srv, err := New(library.New(st, "en"))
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
	ts, _ := testServer(t)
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
	ts, _ := testServer(t)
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
	ts, _ := testServer(t)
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
	ts, st := testServer(t)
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
