package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
	"github.com/pbrdmn/emergency-wikipedia/internal/wikiapi"
)

type Options struct {
	Top       int
	Months    int
	Jobs      int
	Edition   string
	Lang      string
	UserAgent string
	Refresh   bool
	Media     string
	Titles    []string
	Progress  func(phase string, done, total int, detail string)
}

type Ingester struct {
	Store  *store.Store
	Client *wikiapi.Client
}

func New(st *store.Store, ua, lang string) *Ingester {
	return &Ingester{Store: st, Client: wikiapi.New(ua, lang)}
}

func (in *Ingester) Download(ctx context.Context, opts Options) (model.Edition, error) {
	if opts.Top <= 0 {
		opts.Top = 10000
	}
	if opts.Months <= 0 {
		opts.Months = 60
	}
	if opts.Jobs <= 0 {
		opts.Jobs = 4
	}
	if opts.Edition == "" {
		opts.Edition = "default"
	}
	if opts.Lang == "" {
		opts.Lang = "en"
	}
	if opts.Media == "" {
		opts.Media = "lead"
	}
	report := func(phase string, done, total int, detail string) {
		if opts.Progress != nil {
			opts.Progress(phase, done, total, detail)
		}
	}
	ranking := "pageviews"
	if len(opts.Titles) > 0 {
		ranking = "preset"
	}
	params := fmt.Sprintf(`{"top":%d,"months":%d,"ranking":%q}`, opts.Top, opts.Months, ranking)
	ed, err := in.Store.GetOrCreateEdition(ctx, opts.Edition, opts.Lang, "api", "", params)
	if err != nil {
		return ed, err
	}
	if err := in.Store.SetEditionStatus(ctx, ed.ID, "building"); err != nil {
		return ed, err
	}

	var candidates []wikiapi.Candidate
	if len(opts.Titles) > 0 {
		for _, title := range opts.Titles {
			candidates = append(candidates, wikiapi.Candidate{Title: title})
		}
		report("ranking", 1, 1, "curated preset")
	} else {
		var err error
		candidates, err = in.Client.TopCandidates(ctx, opts.Months, func(done, total int, detail string) {
			report("ranking", done, total, detail)
		})
		if err != nil {
			return ed, err
		}
	}
	if len(opts.Titles) == 0 && len(candidates) < opts.Top && opts.Months < 132 {
		if more, err := in.Client.TopCandidates(ctx, 132, func(done, total int, detail string) {
			report("ranking", done, total, detail+" (extending history)")
		}); err == nil && len(more) > len(candidates) {
			candidates = more
		}
	}
	if len(candidates) == 0 {
		return ed, fmt.Errorf("no pageview candidates returned")
	}
	resolveCount := opts.Top + max(200, opts.Top/5)
	if resolveCount > len(candidates) {
		resolveCount = len(candidates)
	}
	pages, err := in.Client.ResolveTitles(ctx, candidates[:resolveCount], func(done, total int, detail string) {
		report("resolving", done, total, detail)
	})
	if err != nil {
		return ed, err
	}
	if len(pages) == 0 {
		return ed, fmt.Errorf("no main-namespace articles resolved")
	}
	sort.SliceStable(pages, func(i, j int) bool {
		if pages[i].Views == pages[j].Views {
			return pages[i].Title < pages[j].Title
		}
		return pages[i].Views > pages[j].Views
	})
	if len(opts.Titles) == 0 && len(pages) > opts.Top {
		pages = pages[:opts.Top]
	}

	known, err := in.Store.KnownTitleSlugs(ctx, ed.ID)
	if err != nil {
		return ed, err
	}
	slugs := assignSlugs(pages, known)
	resolver := func(title string) (string, bool) {
		s, ok := slugs[strings.ToLower(title)]
		return s, ok
	}

	type fetchItem struct {
		page wikiapi.Page
		rank int
	}
	items := make([]fetchItem, 0, len(pages))
	cached := 0
	for i, p := range pages {
		if !opts.Refresh {
			if _, ok := known[strings.ToLower(p.Title)]; ok {
				cached++
				continue
			}
		}
		items = append(items, fetchItem{page: p, rank: i + 1})
	}
	total := len(items)
	if cached > 0 {
		report("fetching", 0, total, fmt.Sprintf("%d already cached", cached))
	} else {
		report("fetching", 0, total, "")
	}

	var done atomic.Int64
	type job struct {
		page wikiapi.Page
		rank int
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	worker := func() {
		defer wg.Done()
		for j := range jobs {
			if ctx.Err() != nil {
				return
			}
			p := j.page
			parsed, err := in.Client.Parse(ctx, p.Title)
			if err == nil {
				base, _ := url.Parse("https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(p.Title, " ", "_")))
				res, cerr := render.Clean(parsed.HTML, parsed.Title, base, resolver)
				if cerr != nil {
					err = cerr
				} else {
					title := parsed.Title
					if title == "" {
						title = p.Title
					}
					a := &model.Article{
						EditionID: ed.ID, PageID: parsed.PageID, Title: title,
						Slug: slugs[strings.ToLower(title)], RevisionID: parsed.RevisionID,
						SourceURL: "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_")),
						HTML:      res.HTML, Text: res.Text, Summary: res.Summary,
						WordCount: res.WordCount, Rank: j.rank, Views: p.Views,
						FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
					}
					if opts.Media != "none" {
						if img, ierr := in.leadImage(ctx, parsed.HTML); ierr == nil {
							a.Image, a.ImageMIME, a.ImageAlt = img.Data, img.MIME, img.Alt
							a.ImageSource, a.ImageAuthor, a.ImageLicense, a.ImageLicenseURL = img.Source, img.Author, img.License, img.LicenseURL
						}
					}
					_, err = in.Store.UpsertArticle(ctx, ed.ID, a, res.Links)
				}
			}
			if err != nil {
				_ = in.Store.SetIngestState(ctx, ed.ID, p.Title, "error", err.Error())
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			} else {
				_ = in.Store.SetIngestState(ctx, ed.ID, p.Title, "done", "")
			}
			n := done.Add(1)
			report("fetching", int(n), total, p.Title)
		}
	}
	wg.Add(opts.Jobs)
	for i := 0; i < opts.Jobs; i++ {
		go worker()
	}
	for _, it := range items {
		select {
		case <-ctx.Done():
			break
		case jobs <- job{page: it.page, rank: it.rank}:
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()

	report("linking", 0, 1, "")
	if _, err := in.Store.ResolveLinks(ctx, ed.ID); err != nil {
		return ed, err
	}
	_ = in.Store.RefreshEditionCounts(ctx, ed.ID)
	report("linking", 1, 1, "")
	if ctx.Err() != nil {
		_ = in.Store.SetEditionStatus(ctx, ed.ID, "partial")
		return ed, ctx.Err()
	}
	if done.Load() == 0 && cached == 0 {
		_ = in.Store.SetEditionStatus(ctx, ed.ID, "failed")
		if firstErr != nil {
			return ed, firstErr
		}
		return ed, fmt.Errorf("no articles downloaded")
	}
	if err := in.Store.SetEditionStatus(ctx, ed.ID, "ready"); err != nil {
		return ed, err
	}
	report("optimizing", 0, 1, "")
	_ = in.Store.Optimize(ctx)
	report("optimizing", 1, 1, "")
	ed, err = in.Store.EditionByName(ctx, opts.Edition)
	return ed, err
}

func (in *Ingester) Update(ctx context.Context, opts Options) (model.Edition, error) {
	if opts.Top <= 0 {
		opts.Top = 10000
	}
	if opts.Months <= 0 {
		opts.Months = 60
	}
	if opts.Jobs <= 0 {
		opts.Jobs = 4
	}
	if opts.Media == "" {
		opts.Media = "lead"
	}
	ed, err := in.Store.ActiveEdition(ctx)
	if err != nil {
		return ed, fmt.Errorf("no edition to update; run wiki download first")
	}
	report := func(phase string, done, total int, detail string) {
		if opts.Progress != nil {
			opts.Progress(phase, done, total, detail)
		}
	}
	if err := in.Store.SetEditionStatus(ctx, ed.ID, "building"); err != nil {
		return ed, err
	}
	candidates, err := in.Client.TopCandidates(ctx, opts.Months, func(done, total int, detail string) {
		report("ranking", done, total, detail)
	})
	if err != nil {
		return ed, err
	}
	resolveCount := opts.Top + max(200, opts.Top/5)
	if resolveCount > len(candidates) {
		resolveCount = len(candidates)
	}
	pages, err := in.Client.ResolveTitles(ctx, candidates[:resolveCount], func(done, total int, detail string) {
		report("resolving", done, total, detail)
	})
	if err != nil {
		return ed, err
	}
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].Views > pages[j].Views })
	if len(pages) > opts.Top {
		pages = pages[:opts.Top]
	}
	titles := make([]string, len(pages))
	for i, p := range pages {
		titles[i] = p.Title
	}
	current, err := in.Client.Revisions(ctx, titles)
	if err != nil {
		return ed, err
	}
	existing, err := in.Store.ArticleRevisions(ctx, ed.ID)
	if err != nil {
		return ed, err
	}
	known, _ := in.Store.KnownTitleSlugs(ctx, ed.ID)
	slugs := assignSlugs(pages, known)
	resolver := func(title string) (string, bool) {
		slug, ok := slugs[strings.ToLower(title)]
		return slug, ok
	}
	var changed []wikiapi.Page
	for _, p := range pages {
		if rev := current[strings.ToLower(p.Title)]; rev > 0 && existing[strings.ToLower(p.Title)] == rev {
			continue
		}
		changed = append(changed, p)
	}
	report("fetching", 0, len(changed), fmt.Sprintf("%d unchanged", len(pages)-len(changed)))
	var done atomic.Int64
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	jobs := make(chan wikiapi.Page)
	worker := func() {
		defer wg.Done()
		for p := range jobs {
			if ctx.Err() != nil {
				return
			}
			parsed, err := in.Client.Parse(ctx, p.Title)
			if err == nil {
				base, _ := url.Parse("https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(p.Title, " ", "_")))
				res, cerr := render.Clean(parsed.HTML, parsed.Title, base, resolver)
				if cerr != nil {
					err = cerr
				} else {
					title := parsed.Title
					if title == "" {
						title = p.Title
					}
					a := &model.Article{
						EditionID: ed.ID, PageID: parsed.PageID, Title: title,
						Slug: slugs[strings.ToLower(title)], RevisionID: parsed.RevisionID,
						SourceURL: "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_")),
						HTML:      res.HTML, Text: res.Text, Summary: res.Summary,
						WordCount: res.WordCount, Rank: 0, Views: p.Views,
						FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
					}
					if opts.Media != "none" {
						if img, ierr := in.leadImage(ctx, parsed.HTML); ierr == nil {
							a.Image, a.ImageMIME, a.ImageAlt = img.Data, img.MIME, img.Alt
							a.ImageSource, a.ImageAuthor, a.ImageLicense, a.ImageLicenseURL = img.Source, img.Author, img.License, img.LicenseURL
						}
					}
					_, err = in.Store.UpsertArticle(ctx, ed.ID, a, res.Links)
				}
			}
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
			n := done.Add(1)
			report("fetching", int(n), len(changed), p.Title)
		}
	}
	wg.Add(opts.Jobs)
	for i := 0; i < opts.Jobs; i++ {
		go worker()
	}
	for _, p := range changed {
		select {
		case <-ctx.Done():
			break
		case jobs <- p:
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		_ = in.Store.SetEditionStatus(ctx, ed.ID, "partial")
		return ed, ctx.Err()
	}
	report("linking", 0, 1, "")
	_, err = in.Store.ResolveLinks(ctx, ed.ID)
	_ = in.Store.RefreshEditionCounts(ctx, ed.ID)
	report("linking", 1, 1, "")
	if err != nil {
		return ed, err
	}
	if len(changed) > 0 && firstErr != nil && done.Load() == 0 {
		_ = in.Store.SetEditionStatus(ctx, ed.ID, "failed")
		return ed, firstErr
	}
	_ = in.Store.SetEditionStatus(ctx, ed.ID, "ready")
	report("optimizing", 0, 1, "")
	_ = in.Store.Optimize(ctx)
	report("optimizing", 1, 1, "")
	return in.Store.EditionByName(ctx, ed.Name)
}

func assignSlugs(pages []wikiapi.Page, known map[string]string) map[string]string {
	used := make(map[string]string)
	out := make(map[string]string, len(known)+len(pages))
	for title, slug := range known {
		out[strings.ToLower(title)] = slug
		used[slug] = title
	}
	for _, p := range pages {
		key := strings.ToLower(p.Title)
		if _, ok := out[key]; ok {
			continue
		}
		slug := store.Slugify(p.Title)
		if other, ok := used[slug]; ok && !strings.EqualFold(other, p.Title) {
			slug = fmt.Sprintf("%s-%d", slug, p.PageID)
		}
		used[slug] = p.Title
		out[key] = slug
	}
	return out
}

func (in *Ingester) DefaultEdition(ctx context.Context) (model.Edition, error) {
	ed, err := in.Store.ActiveEdition(ctx)
	if err == nil {
		return ed, nil
	}
	return in.Store.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
}

func (in *Ingester) SearchRemote(ctx context.Context, term string, limit int, refresh, offline bool) ([]model.SearchCandidate, error) {
	if !refresh {
		if js, _, err := in.Store.LoadRemoteSearch(ctx, term); err == nil {
			var cached []model.SearchCandidate
			if jsonUnmarshal(js, &cached) == nil && len(cached) > 0 {
				return cached, nil
			}
		}
	}
	if offline {
		return nil, fmt.Errorf("no cached search results for %q", term)
	}
	res, err := in.Client.Search(ctx, term, limit)
	if err != nil {
		return nil, err
	}
	if js, err := jsonMarshal(res); err == nil {
		_ = in.Store.SaveRemoteSearch(ctx, term, js)
	}
	return res, nil
}

func (in *Ingester) FetchTitle(ctx context.Context, title string, rank int) (model.Article, error) {
	a, err := in.FetchTitleNoResolve(ctx, title, rank)
	if err != nil {
		return a, err
	}
	_, _ = in.Store.ResolveLinks(ctx, a.EditionID)
	_ = in.Store.RefreshEditionCounts(ctx, a.EditionID)
	return a, nil
}

// FetchTitleNoResolve stores an article but leaves edition-wide link
// resolution to the caller. Bulk link jobs use this to avoid resolving the
// entire link table after every article.
func (in *Ingester) FetchTitleNoResolve(ctx context.Context, title string, rank int) (model.Article, error) {
	ed, err := in.DefaultEdition(ctx)
	if err != nil {
		return model.Article{}, err
	}
	known, err := in.Store.KnownTitleSlugs(ctx, ed.ID)
	if err != nil {
		return model.Article{}, err
	}
	parsed, err := in.Client.Parse(ctx, title)
	if err != nil {
		return model.Article{}, err
	}
	if parsed.Title == "" {
		parsed.Title = title
	}
	if _, ok := known[strings.ToLower(parsed.Title)]; !ok {
		known[strings.ToLower(parsed.Title)] = store.Slugify(parsed.Title)
	}
	resolver := func(t string) (string, bool) {
		s, ok := known[strings.ToLower(t)]
		return s, ok
	}
	base, _ := url.Parse("https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(parsed.Title, " ", "_")))
	res, err := render.Clean(parsed.HTML, parsed.Title, base, resolver)
	if err != nil {
		return model.Article{}, err
	}
	a := &model.Article{
		EditionID: ed.ID, PageID: parsed.PageID, Title: parsed.Title,
		Slug: store.Slugify(parsed.Title), RevisionID: parsed.RevisionID,
		SourceURL: "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(parsed.Title, " ", "_")),
		HTML:      res.HTML, Text: res.Text, Summary: res.Summary, WordCount: res.WordCount,
		Rank: rank, FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
	}
	if img, ierr := in.leadImage(ctx, parsed.HTML); ierr == nil {
		a.Image, a.ImageMIME, a.ImageAlt = img.Data, img.MIME, img.Alt
		a.ImageSource, a.ImageAuthor, a.ImageLicense, a.ImageLicenseURL = img.Source, img.Author, img.License, img.LicenseURL
	}
	if _, err := in.Store.UpsertArticle(ctx, ed.ID, a, res.Links); err != nil {
		return model.Article{}, err
	}
	return in.Store.GetArticleByTitle(ctx, parsed.Title)
}

type imageData struct {
	Data       []byte
	MIME       string
	Alt        string
	Source     string
	Author     string
	License    string
	LicenseURL string
}

func (in *Ingester) leadImage(ctx context.Context, rawHTML string) (imageData, error) {
	imgURL, alt := render.LeadImage(rawHTML)
	if imgURL == "" {
		return imageData{}, fmt.Errorf("no lead image")
	}
	data, mime, err := in.Client.FetchImage(ctx, imgURL)
	if err != nil {
		return imageData{}, err
	}
	img := imageData{Data: data, MIME: mime, Alt: alt, Source: imgURL}
	if meta, err := in.Client.ImageMetadata(ctx, imgURL); err == nil {
		img.Author, img.License, img.LicenseURL = meta.Author, meta.License, meta.LicenseURL
	}
	return img, nil
}

// EnrichImages fills in lead images for articles that were built before image
// support was enabled. It uses batched pageimages queries and does not re-fetch
// article HTML.
func (in *Ingester) EnrichImages(ctx context.Context, editionID int64, limit int, progress func(done, total int, detail string)) (int, int, error) {
	titles, err := in.Store.ArticleTitles(ctx, editionID)
	if err != nil {
		return 0, 0, err
	}
	if limit > 0 && len(titles) > limit {
		titles = titles[:limit]
	}
	total := len(titles)
	stored, attempted := 0, 0
	for start := 0; start < len(titles); start += 50 {
		end := start + 50
		if end > len(titles) {
			end = len(titles)
		}
		chunk := titles[start:end]
		images, err := in.Client.PageImages(ctx, chunk)
		if err != nil {
			return stored, attempted, err
		}
		for _, title := range chunk {
			if ctx.Err() != nil {
				return stored, attempted, ctx.Err()
			}
			info := images[strings.ToLower(title)]
			if info.URL == "" {
				continue
			}
			attempted++
			data, mime, err := in.Client.FetchImage(ctx, info.URL)
			if err != nil {
				continue
			}
			author, license, licenseURL := "", "", ""
			if meta, err := in.Client.ImageMetadata(ctx, info.URL); err == nil {
				author, license, licenseURL = meta.Author, meta.License, meta.LicenseURL
			}
			if err := in.Store.SetArticleImageByTitle(ctx, editionID, title, data, mime, info.Alt, info.URL, author, license, licenseURL); err != nil {
				return stored, attempted, err
			}
			stored++
			if progress != nil {
				progress(stored, total, title)
			}
		}
	}
	return stored, attempted, nil
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
