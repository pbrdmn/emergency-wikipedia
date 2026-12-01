package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/pbrdmn/emergency-wikipedia/internal/library"
	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/presets"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
	"github.com/pbrdmn/emergency-wikipedia/internal/version"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var pageNames = []string{"home", "search", "article", "bookmarks", "history", "missing", "about", "job", "jobs", "emergency", "emergency_cards", "collections", "collection"}

type pageData struct {
	Title     string
	Query     string
	Results   []model.SearchResult
	Popular   []model.SearchResult
	History   []store.HistoryEntry
	Bookmarks []store.Bookmark
	Stats     model.Stats
	Edition   model.Edition
	Article   model.Article
	TOC       []struct {
		Level int
		ID    string
		Text  string
	}
	Backlinks        []model.Backlink
	Related          []model.Backlink
	Bookmarked       bool
	Print            bool
	HasImage         bool
	PageClass        string
	Version          string
	FetcherAvailable bool
	FetchError       string
	MissingLinks     int
	JobsAvailable    bool
	Job              model.Job
	JobArticleTitle  string
	JobArticleSlug   string
	JobRunning       bool
	JobPercent       int
	CSRF             string
	RunningJobs      int
	Jobs             []jobView
	Emergency        []emergencyTopic
	Collections      []model.Collection
	Collection       model.Collection
	CollectionItems  []model.SearchResult
	RecentSearches   []string
	SavedSearches    []string
	JobUpdatedAgo    string
	JobRate          string
	JobETA           string
	JobStale         bool
}

type emergencyTopic struct {
	Title     string
	Slug      string
	Summary   string
	Available bool
}

type jobView struct {
	Job         model.Job
	SourceTitle string
	SourceSlug  string
	Percent     int
	UpdatedAgo  string
	Rate        string
	ETA         string
	Stale       bool
}

type Fetcher func(context.Context, string) (model.Article, error)

type JobManager interface {
	StartFetchLinks(context.Context, int64, int) (model.Job, error)
	StartFetchTitles(context.Context, int64, string, []string) (model.Job, error)
	GetJob(context.Context, int64) (model.Job, error)
	DeleteJob(context.Context, int64) error
	ResumeJob(context.Context, int64) (model.Job, error)
}

type Server struct {
	lib         *library.Library
	fetcher     Fetcher
	jobs        JobManager
	fetchGroup  singleflight.Group
	logger      *log.Logger
	logRequests bool
	csrf        string
	token       string
	pages       map[string]*template.Template
	partials    *template.Template
}

func New(lib *library.Library, fetcher Fetcher, jobs JobManager) (*Server, error) {
	funcs := template.FuncMap{
		"safeHTML": func(s string) template.HTML { return template.HTML(s) },
		"markSnippet": func(s string) template.HTML {
			e := html.EscapeString(s)
			e = strings.ReplaceAll(e, "\x01", "<mark>")
			e = strings.ReplaceAll(e, "\x02", "</mark>")
			return template.HTML(e)
		},
		"humanBytes": humanBytes,
		"wikiURL": func(title string) string {
			return "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
		},
		"lower":      strings.ToLower,
		"pathEscape": url.PathEscape,
	}
	s := &Server{lib: lib, fetcher: fetcher, jobs: jobs, logger: log.Default(), csrf: newCSRFToken(), pages: make(map[string]*template.Template)}
	for _, name := range pageNames {
		t, err := template.New("base").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	p, err := template.New("partials").Funcs(funcs).ParseFS(templateFS, "templates/partials.html", "templates/search.html", "templates/missing.html", "templates/job.html")
	if err != nil {
		return nil, err
	}
	s.partials = p
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("GET /", s.home)
	mux.HandleFunc("GET /search", s.search)
	mux.HandleFunc("GET /wiki/{slug}", s.article)
	mux.HandleFunc("GET /print/{slug}", s.print)
	mux.HandleFunc("GET /missing", s.missing)
	mux.HandleFunc("POST /fetch", s.fetchMissing)
	mux.HandleFunc("POST /fetch-links", s.fetchLinks)
	mux.HandleFunc("GET /emergency", s.emergency)
	mux.HandleFunc("GET /emergency/cards", s.emergencyCards)
	mux.HandleFunc("POST /emergency/fetch", s.fetchEmergencyTopics)
	mux.HandleFunc("GET /collections", s.collectionsPage)
	mux.HandleFunc("POST /collections/add", s.addToCollection)
	mux.HandleFunc("GET /collections/{name}", s.collectionPage)
	mux.HandleFunc("POST /collections/{name}/delete", s.deleteCollection)
	mux.HandleFunc("POST /collections/{name}/remove", s.removeFromCollection)
	mux.HandleFunc("GET /collections/{name}/export/{format}", s.exportCollection)
	mux.HandleFunc("GET /jobs", s.jobsPage)
	mux.HandleFunc("POST /jobs/{id}/delete", s.deleteJob)
	mux.HandleFunc("POST /jobs/{id}/resume", s.resumeJob)
	mux.HandleFunc("GET /jobs/{id}", s.job)
	mux.HandleFunc("GET /jobs/{id}/status", s.jobStatus)
	mux.HandleFunc("GET /bookmarks", s.bookmarks)
	mux.HandleFunc("POST /bookmarks/{id}", s.toggleBookmark)
	mux.HandleFunc("GET /history", s.history)
	mux.HandleFunc("GET /random", s.random)
	mux.HandleFunc("GET /export/{slug}/{format}", s.export)
	mux.HandleFunc("GET /image/{id}", s.image)
	mux.HandleFunc("GET /about", s.about)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/search", s.apiSearch)
	mux.HandleFunc("GET /api/stats", s.apiStats)
	mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	mux.HandleFunc("GET /sw.js", s.serviceWorker)
	var handler http.Handler = mux
	if s.logRequests {
		handler = s.requestLogger(handler)
	}
	handler = s.auth(handler)
	return securityHeaders(handler)
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token == "" {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/static/"),
			r.URL.Path == "/manifest.webmanifest",
			r.URL.Path == "/sw.js",
			r.URL.Path == "/healthz":
			next.ServeHTTP(w, r)
			return
		}
		got := ""
		if c, err := r.Cookie("wiki_token"); err == nil {
			got = c.Value
		}
		if got == "" {
			got = r.URL.Query().Get("token")
		}
		if got == "" {
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				got = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if len(got) == len(s.token) && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1 {
			if r.URL.Query().Get("token") != "" {
				http.SetCookie(w, &http.Cookie{Name: "wiki_token", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="wiki"`)
		http.Error(w, "Unauthorized: append ?token=... or set the wiki_token cookie", http.StatusUnauthorized)
	})
}

func (s *Server) apiStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.lib.Stats(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	running, _ := s.lib.Store.CountRunningJobs(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"edition": st.Edition, "articles": st.Articles, "words": st.Words,
		"links": st.Links, "resolved_links": st.Resolved, "bookmarks": st.Bookmarks,
		"running_jobs": running, "db_bytes": st.DBBytes, "version": version.Version,
	})
}

func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	_, _ = w.Write([]byte(`{"name":"Emergency Wikipedia","short_name":"Wiki","start_url":"/","display":"standalone","background_color":"#f8f7f4","theme_color":"#7a1f1f","icons":[{"src":"/static/favicon.svg","sizes":"any","type":"image/svg+xml","purpose":"any"}]}`))
}

func (s *Server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = w.Write([]byte(`const CACHE="wiki-offline-v2";
const SHELL=["/static/style.css","/static/app.js","/static/vendor/htmx.min.js","/static/favicon.svg","/static/offline.html"];
self.addEventListener("install",e=>e.waitUntil(caches.open(CACHE).then(c=>c.addAll(SHELL)).then(()=>self.skipWaiting())));
self.addEventListener("activate",e=>e.waitUntil(caches.keys().then(keys=>Promise.all(keys.filter(k=>k!==CACHE).map(k=>caches.delete(k)))).then(()=>self.clients.claim())));
self.addEventListener("fetch",e=>{
  if(e.request.method!=="GET") return;
  const url=new URL(e.request.url);
  if(url.origin!==location.origin) return;
  if(url.pathname.startsWith("/static/") || url.pathname.startsWith("/image/")){
    e.respondWith(caches.match(e.request).then(hit=>hit || fetch(e.request).then(r=>{const copy=r.clone();caches.open(CACHE).then(c=>c.put(e.request,copy));return r})));
    return;
  }
  e.respondWith(fetch(e.request).then(r=>{const copy=r.clone();caches.open(CACHE).then(c=>c.put(e.request,copy));return r}).catch(()=>caches.match(e.request).then(hit=>hit || (e.request.mode==="navigate" ? caches.match("/static/offline.html") : Response.error()))));
});`))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) baseData(ctx context.Context) pageData {
	d := pageData{Version: version.Version, FetcherAvailable: s.fetcher != nil, JobsAvailable: s.jobs != nil, CSRF: s.csrf}
	d.RunningJobs, _ = s.lib.Store.CountRunningJobs(ctx)
	ed, err := s.lib.Edition(ctx)
	if err == nil {
		d.Edition = ed
		d.Stats, _ = s.lib.Stats(ctx)
	}
	return d
}

func (s *Server) render(w http.ResponseWriter, name string, d pageData) {
	t, ok := s.pages[name]
	if !ok {
		http.Error(w, "template not found", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "base", d); err != nil {
		fmt.Fprintf(w, "render error: %v", err)
	}
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	d := s.baseData(ctx)
	d.Title = ""
	d.Popular, _ = s.lib.Popular(ctx, 12)
	d.History, _ = s.lib.History(ctx, 5)
	d.Bookmarks, _ = s.lib.Bookmarks(ctx)
	d.RecentSearches, _ = s.lib.RecentSearches(ctx, 6)
	d.SavedSearches, _ = s.lib.Store.SavedSearches(ctx)
	if len(d.Bookmarks) > 5 {
		d.Bookmarks = d.Bookmarks[:5]
	}
	s.render(w, "home", d)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	d := s.baseData(ctx)
	d.Title = "Search"
	d.Query = q
	if q != "" {
		d.Results, _ = s.lib.Search(ctx, q, 50, 0)
	}
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = s.partials.ExecuteTemplate(w, "search_results", d)
		return
	}
	s.render(w, "search", d)
}

func (s *Server) article(w http.ResponseWriter, r *http.Request) {
	s.renderArticle(w, r, false)
}

func (s *Server) print(w http.ResponseWriter, r *http.Request) {
	s.renderArticle(w, r, true)
}

func (s *Server) renderArticle(w http.ResponseWriter, r *http.Request, printMode bool) {
	ctx := r.Context()
	slug := r.PathValue("slug")
	v, err := s.lib.ViewBySlug(ctx, slug)
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusNotFound)
		d := s.baseData(ctx)
		d.Title = "Article not found"
		d.PageClass = "error"
		s.render(w, "missing", d)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if !printMode {
		_ = s.lib.RecordView(ctx, v.Article.ID)
	}
	d := s.baseData(ctx)
	d.Title = v.Article.Title
	d.Article = v.Article
	d.Backlinks = v.Backlinks
	d.Related = v.Related
	d.Bookmarked = v.Bookmarked
	d.HasImage = v.HasImage
	d.Print = printMode
	d.Collections, _ = s.lib.Store.Collections(ctx)
	if !printMode && s.jobs != nil {
		if links, err := s.lib.Store.OutgoingLinks(ctx, v.Article.ID); err == nil {
			for _, l := range links {
				if l.TargetID == 0 {
					d.MissingLinks++
				}
			}
		}
	}
	d.PageClass = "reader"
	for _, h := range v.TOC {
		d.TOC = append(d.TOC, struct {
			Level int
			ID    string
			Text  string
		}{h.Level, h.ID, h.Text})
	}
	s.render(w, "article", d)
}

func (s *Server) fetchMissing(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if !s.validCSRF(r) {
		s.logf("fetch: rejected csrf=missing/invalid origin=%q host=%q site=%q", r.Header.Get("Origin"), r.Host, r.Header.Get("Sec-Fetch-Site"))
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	if s.fetcher == nil {
		http.Error(w, "online fetching is not available", http.StatusServiceUnavailable)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" || len([]rune(title)) > 300 {
		http.Error(w, "invalid article title", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if a, err := s.lib.Store.GetArticleByTitle(ctx, title); err == nil {
		redirectArticle(w, r, a.Slug)
		return
	}
	started := time.Now()
	s.logf("fetch: start  %q", title)
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	result, err, _ := s.fetchGroup.Do(strings.ToLower(title), func() (any, error) {
		return s.fetcher(fetchCtx, title)
	})
	if err != nil {
		s.logf("fetch: error  %q: %v (%.1fs)", title, err, time.Since(started).Seconds())
		d := s.baseData(ctx)
		d.Title = title
		d.FetchError = fmt.Sprintf("Could not fetch %q: %v", title, err)
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_ = s.partials.ExecuteTemplate(w, "fetch_status", d)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		s.render(w, "missing", d)
		return
	}
	a, ok := result.(model.Article)
	if !ok || a.Slug == "" {
		s.logf("fetch: error  %q: empty result (%.1fs)", title, time.Since(started).Seconds())
		http.Error(w, "fetch returned no article", http.StatusBadGateway)
		return
	}
	s.logf("fetch: ok     %q -> %s (%.1fs)", title, a.Slug, time.Since(started).Seconds())
	redirectArticle(w, r, a.Slug)
}

func redirectArticle(w http.ResponseWriter, r *http.Request, slug string) {
	target := "/wiki/" + url.PathEscape(slug)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("X-Wiki-Replace", target)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<p>Fetched. Opening article…</p>"))
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func newCSRFToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) validCSRF(r *http.Request) bool {
	if s.csrf == "" {
		return false
	}
	got := r.FormValue("csrf")
	if got == "" {
		got = r.Header.Get("X-CSRF-Token")
	}
	if len(got) != len(s.csrf) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.csrf)) == 1
}

func sameOrigin(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	origin := r.Header.Get("Origin")
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		if strings.EqualFold(u.Host, r.Host) {
			return true
		}
		// Browsers classify localhost and 127.0.0.1 as different sites, so
		// Sec-Fetch-Site may say "cross-site" even though both are loopback.
		return isLoopbackHost(u.Hostname()) && isLoopbackHost(hostname(r.Host))
	}
	return site != "cross-site"
}

func hostname(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (s *Server) missing(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	title := strings.TrimSpace(r.URL.Query().Get("title"))
	if title != "" {
		if a, err := s.lib.Store.GetArticleByTitle(ctx, title); err == nil {
			http.Redirect(w, r, "/wiki/"+url.PathEscape(a.Slug), http.StatusFound)
			return
		}
	}
	d := s.baseData(ctx)
	d.Title = title
	if title == "" {
		d.Title = "Article not available"
	}
	s.render(w, "missing", d)
}

func (s *Server) bookmarks(w http.ResponseWriter, r *http.Request) {
	d := s.baseData(r.Context())
	d.Title = "Bookmarks"
	d.Bookmarks, _ = s.lib.Bookmarks(r.Context())
	s.render(w, "bookmarks", d)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	d := s.baseData(r.Context())
	d.Title = "History"
	d.History, _ = s.lib.History(r.Context(), 100)
	s.render(w, "history", d)
}

func (s *Server) random(w http.ResponseWriter, r *http.Request) {
	v, err := s.lib.Random(r.Context())
	if err != nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/wiki/"+url.PathEscape(v.Article.Slug), http.StatusFound)
}

func (s *Server) toggleBookmark(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad article id", 400)
		return
	}
	ctx := r.Context()
	on, err := s.lib.ToggleBookmark(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a, err := s.lib.Store.GetArticleByID(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	d := pageData{Article: a, Bookmarked: on}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "bookmark_button", d)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	format := strings.ToLower(r.PathValue("format"))
	data, ext, err := s.lib.Export(r.Context(), slug, format)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	ct := "text/plain; charset=utf-8"
	switch ext {
	case "html":
		ct = "text/html; charset=utf-8"
	case "md":
		ct = "text/markdown; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", slug+"."+ext))
	}
	_, _ = w.Write(data)
}

func (s *Server) fetchLinks(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if !s.validCSRF(r) {
		s.logf("fetch-links: rejected csrf=missing/invalid origin=%q host=%q site=%q", r.Header.Get("Origin"), r.Host, r.Header.Get("Sec-Fetch-Site"))
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	if s.jobs == nil {
		http.Error(w, "background link fetching is not available", http.StatusServiceUnavailable)
		return
	}
	articleID, err := strconv.ParseInt(r.FormValue("article_id"), 10, 64)
	if err != nil || articleID <= 0 {
		http.Error(w, "invalid article id", http.StatusBadRequest)
		return
	}
	job, err := s.jobs.StartFetchLinks(r.Context(), articleID, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/jobs/%d", job.ID), http.StatusSeeOther)
}

func (s *Server) collectionsPage(w http.ResponseWriter, r *http.Request) {
	d := s.baseData(r.Context())
	d.Title = "Collections"
	d.Collections, _ = s.lib.Store.Collections(r.Context())
	s.render(w, "collections", d)
}

func (s *Server) collectionPage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	ctx := r.Context()
	cs, _ := s.lib.Store.Collections(ctx)
	var found model.Collection
	for _, c := range cs {
		if c.Name == name {
			found = c
			break
		}
	}
	if found.ID == 0 {
		http.NotFound(w, r)
		return
	}
	d := s.baseData(ctx)
	d.Title = name
	d.Collection = found
	d.CollectionItems, _ = s.lib.Store.CollectionItems(ctx, name)
	s.render(w, "collection", d)
}

func (s *Server) addToCollection(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	articleID, err := strconv.ParseInt(r.FormValue("article_id"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	if err != nil || articleID <= 0 || name == "" {
		http.Error(w, "invalid collection request", http.StatusBadRequest)
		return
	}
	if err := s.lib.Store.AddToCollection(r.Context(), name, articleID); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/collections/"+url.PathEscape(name), http.StatusSeeOther)
}

func (s *Server) deleteCollection(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	name := r.PathValue("name")
	if err := s.lib.Store.DeleteCollection(r.Context(), name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/collections", http.StatusSeeOther)
}

func (s *Server) removeFromCollection(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	articleID, err := strconv.ParseInt(r.FormValue("article_id"), 10, 64)
	name := r.PathValue("name")
	if err != nil || articleID <= 0 {
		http.Error(w, "invalid article", http.StatusBadRequest)
		return
	}
	if err := s.lib.Store.RemoveFromCollection(r.Context(), name, articleID); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/collections/"+url.PathEscape(name), http.StatusSeeOther)
}

func (s *Server) exportCollection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	format := r.PathValue("format")
	data, ext, err := s.lib.ExportCollection(r.Context(), name, format)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	ct := "text/plain; charset=utf-8"
	switch ext {
	case "html":
		ct = "text/html; charset=utf-8"
	case "md":
		ct = "text/markdown; charset=utf-8"
	case "epub":
		ct = "application/epub+zip"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+"."+ext))
	_, _ = w.Write(data)
}

func (s *Server) emergency(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := s.baseData(ctx)
	d.Title = "Emergency"
	d.Emergency = s.emergencyTopics(ctx)
	s.render(w, "emergency", d)
}

func (s *Server) fetchEmergencyTopics(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	if s.jobs == nil {
		http.Error(w, "background fetching is not available", http.StatusServiceUnavailable)
		return
	}
	ed, err := s.lib.Edition(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	job, err := s.jobs.StartFetchTitles(r.Context(), ed.ID, "refresh_titles", presets.Emergency)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/jobs/%d", job.ID), http.StatusSeeOther)
}

func (s *Server) emergencyCards(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := s.baseData(ctx)
	d.Title = "Emergency cards"
	d.Emergency = s.emergencyTopics(ctx)
	s.render(w, "emergency_cards", d)
}

func (s *Server) emergencyTopics(ctx context.Context) []emergencyTopic {
	var out []emergencyTopic
	for _, title := range presets.Emergency {
		topic := emergencyTopic{Title: title}
		if a, err := s.lib.Store.GetArticleByTitle(ctx, title); err == nil {
			topic.Available = true
			topic.Slug = a.Slug
			topic.Summary = a.Summary
		}
		out = append(out, topic)
	}
	return out
}

func (s *Server) jobsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _ = s.lib.Store.MarkStaleJobs(ctx, time.Now().Add(-3*time.Minute))
	d := s.baseData(ctx)
	d.Title = "Background jobs"
	jobs, err := s.lib.Store.RecentJobs(ctx, 50)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		ri := jobs[i].Status == "queued" || jobs[i].Status == "running"
		rj := jobs[j].Status == "queued" || jobs[j].Status == "running"
		if ri != rj {
			return ri
		}
		return jobs[i].ID > jobs[j].ID
	})
	for _, job := range jobs {
		v := makeJobView(ctx, s.lib.Store, job)
		d.Jobs = append(d.Jobs, v)
	}
	s.render(w, "jobs", d)
}

func makeJobView(ctx context.Context, st *store.Store, job model.Job) jobView {
	v := jobView{Job: job}
	if job.Total > 0 {
		v.Percent = job.Done * 100 / job.Total
	}
	if a, err := st.GetArticleByID(ctx, job.SourceID); err == nil {
		v.SourceTitle = a.Title
		v.SourceSlug = a.Slug
	}
	v.UpdatedAgo, v.Rate, v.ETA = jobTiming(job)
	v.Stale = (job.Status == "running" || job.Status == "queued") && staleJob(job)
	return v
}

func jobTiming(job model.Job) (updatedAgo, rate, eta string) {
	now := time.Now()
	if t, err := time.Parse(time.RFC3339, job.UpdatedAt); err == nil {
		updatedAgo = humanAgo(now.Sub(t))
	}
	created, err := time.Parse(time.RFC3339, job.CreatedAt)
	if err != nil || job.Done == 0 {
		return
	}
	elapsed := now.Sub(created).Minutes()
	if elapsed <= 0 {
		return
	}
	r := float64(job.Done) / elapsed
	if r > 0 {
		rate = fmt.Sprintf("%.1f/min", r)
		if job.Total > job.Done && (job.Status == "running" || job.Status == "queued") {
			eta = humanDuration(time.Duration(float64(job.Total-job.Done)/r) * time.Minute)
		}
	}
	return
}

func staleJob(job model.Job) bool {
	t, err := time.Parse(time.RFC3339, job.UpdatedAt)
	return err == nil && time.Since(t) > 3*time.Minute
}

func humanAgo(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.jobs == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.jobs.DeleteJob(r.Context(), id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/jobs", http.StatusSeeOther)
}

func (s *Server) resumeJob(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.jobs == nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.jobs.ResumeJob(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/jobs/%d", id), http.StatusSeeOther)
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.jobs == nil {
		http.NotFound(w, r)
		return
	}
	job, err := s.jobs.GetJob(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d := s.baseData(r.Context())
	d.Title = "Background job"
	v := makeJobView(r.Context(), s.lib.Store, job)
	d.Job = job
	d.JobRunning = job.Status == "queued" || job.Status == "running"
	d.JobPercent = v.Percent
	d.JobArticleTitle = v.SourceTitle
	d.JobArticleSlug = v.SourceSlug
	d.JobUpdatedAgo, d.JobRate, d.JobETA, d.JobStale = v.UpdatedAgo, v.Rate, v.ETA, v.Stale
	s.render(w, "job", d)
}

func (s *Server) jobStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.jobs == nil {
		http.NotFound(w, r)
		return
	}
	job, err := s.jobs.GetJob(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d := s.baseData(r.Context())
	v := makeJobView(r.Context(), s.lib.Store, job)
	d.Job = job
	d.JobRunning = job.Status == "queued" || job.Status == "running"
	d.JobPercent = v.Percent
	d.JobArticleTitle = v.SourceTitle
	d.JobArticleSlug = v.SourceSlug
	d.JobUpdatedAgo, d.JobRate, d.JobETA, d.JobStale = v.UpdatedAgo, v.Rate, v.ETA, v.Stale
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.partials.ExecuteTemplate(w, "job_status", d)
}

func (s *Server) image(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, mime, err := s.lib.Image(r.Context(), id)
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

func (s *Server) about(w http.ResponseWriter, r *http.Request) {
	d := s.baseData(r.Context())
	d.Title = "About"
	s.render(w, "about", d)
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.lib.Store.Integrity(r.Context()); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 20
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 100 {
		limit = n
	}
	res, err := s.lib.Search(r.Context(), q, limit, 0)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"query": q, "results": res})
}

func (s *Server) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		s.logf("%s %s %d %s", r.Method, r.URL.RequestURI(), sw.status, time.Since(started).Round(time.Millisecond))
	})
}

// Run starts the HTTP server and blocks until the context is cancelled.
func Run(ctx context.Context, lib *library.Library, fetcher Fetcher, jobs JobManager, addr, token string, logRequests bool) error {
	s, err := New(lib, fetcher, jobs)
	if err != nil {
		return err
	}
	s.logRequests = logRequests
	s.token = token
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
