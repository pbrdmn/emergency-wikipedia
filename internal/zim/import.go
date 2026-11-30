package zim

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

type ImportOptions struct {
	Edition  string
	Limit    int
	Progress func(done, total int, title string)
}

func Import(ctx context.Context, st *store.Store, path string, opts ImportOptions) (model.Edition, error) {
	ar, err := Open(path)
	if err != nil {
		return model.Edition{}, err
	}
	defer ar.Close()

	if opts.Edition == "" {
		opts.Edition = "zim"
	}
	meta, _ := ar.Metadata()
	sourceRef := meta["Name"]
	if sourceRef == "" {
		sourceRef = filepath.Base(path)
	}
	ed, err := st.GetOrCreateEdition(ctx, opts.Edition, meta["Language"], "zim", sourceRef, "{}")
	if err != nil {
		return ed, err
	}
	if err := st.SetEditionStatus(ctx, ed.ID, "building"); err != nil {
		return ed, err
	}

	var entries []Entry
	seen := make(map[string]bool)
	_ = ar.Iterate(func(e Entry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.Namespace != 'C' && e.Namespace != 'A' {
			return nil
		}
		if !strings.HasPrefix(strings.ToLower(e.MIMEType), "text/html") {
			return nil
		}
		if strings.HasPrefix(e.Path, "_") || strings.HasPrefix(e.Path, "M/") {
			return nil
		}
		title := strings.TrimSpace(e.Title)
		if title == "" {
			t, _ := url.PathUnescape(e.Path)
			title = strings.ReplaceAll(t, "_", " ")
		}
		if title == "" || strings.HasPrefix(title, "_") || strings.EqualFold(title, "Main Page") || utilityTitle(title) || seen[strings.ToLower(title)] {
			return nil
		}
		seen[strings.ToLower(title)] = true
		e.Title = title
		entries = append(entries, e)
		return nil
	})
	if len(entries) == 0 {
		return ed, fmt.Errorf("no HTML articles found in ZIM archive")
	}
	if opts.Limit > 0 && len(entries) > opts.Limit {
		entries = entries[:opts.Limit]
	}

	slugMap := make(map[string]string, len(entries))
	used := make(map[string]string)
	for _, e := range entries {
		slug := store.Slugify(e.Title)
		if other, ok := used[slug]; ok && !strings.EqualFold(other, e.Title) {
			slug += "-" + store.Slugify(e.Path)
		}
		used[slug] = e.Title
		slugMap[strings.ToLower(e.Title)] = slug
	}
	resolver := func(title string) (string, bool) {
		s, ok := slugMap[strings.ToLower(title)]
		return s, ok
	}

	total := len(entries)
	for i, e := range entries {
		if ctx.Err() != nil {
			_ = st.SetEditionStatus(ctx, ed.ID, "partial")
			return ed, ctx.Err()
		}
		raw, err := ar.Content(e)
		if err != nil {
			_ = st.SetIngestState(ctx, ed.ID, e.Title, "error", err.Error())
			continue
		}
		base, _ := url.Parse("https://zim.local/wiki/" + url.PathEscape(strings.TrimPrefix(e.Path, "A/")))
		res, err := render.Clean(string(raw), e.Title, base, resolver)
		if err != nil {
			_ = st.SetIngestState(ctx, ed.ID, e.Title, "error", err.Error())
			continue
		}
		a := &model.Article{
			EditionID: ed.ID, PageID: 0, Title: e.Title, Slug: slugMap[strings.ToLower(e.Title)],
			SourceURL: "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(e.Title, " ", "_")),
			HTML:      res.HTML, Text: res.Text, Summary: res.Summary, WordCount: res.WordCount,
			Rank: 0, FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
		}
		if _, err := st.UpsertArticle(ctx, ed.ID, a, res.Links); err != nil {
			_ = st.SetIngestState(ctx, ed.ID, e.Title, "error", err.Error())
			continue
		}
		_ = st.SetIngestState(ctx, ed.ID, e.Title, "done", "")
		if opts.Progress != nil {
			opts.Progress(i+1, total, e.Title)
		}
	}
	if _, err := st.ResolveLinks(ctx, ed.ID); err != nil {
		return ed, err
	}
	_ = st.RefreshEditionCounts(ctx, ed.ID)
	_ = st.SetEditionStatus(ctx, ed.ID, "ready")
	_ = st.Optimize(ctx)
	return st.EditionByName(ctx, opts.Edition)
}

func utilityTitle(title string) bool {
	parts := strings.SplitN(title, ":", 2)
	if len(parts) != 2 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(parts[0])) {
	case "special", "wikipedia", "file", "image", "template", "help", "category", "portal", "talk", "draft", "module", "mediawiki", "user", "book", "timedtext":
		return true
	}
	return false
}
