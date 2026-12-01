package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/search"
)

func TestStoreLifecycle(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "lib.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, err := st.GetOrCreateEdition(ctx, "test", "en", "api", "", "{}")
	if err != nil {
		t.Fatal(err)
	}

	target := &model.Article{
		EditionID: ed.ID, PageID: 2, Title: "Target Article", Slug: "target-article",
		HTML: `<div class="mw-parser-output"><p>Target body text.</p></div>`,
		Text: "Target body text.", Summary: "Target body text.", WordCount: 3,
		FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
	}
	if _, err := st.UpsertArticle(ctx, ed.ID, target, nil); err != nil {
		t.Fatal(err)
	}
	source := &model.Article{
		EditionID: ed.ID, PageID: 1, Title: "Black Hole", Slug: "black-hole",
		HTML:    `<div class="mw-parser-output"><p>Black hole links to <a href="/wiki/target-article">target</a>.</p></div>`,
		Text:    "Black hole links to target article. Event horizon and gravity.",
		Summary: "Black hole links to target.", WordCount: 8,
		FetchedAt: time.Now().UTC().Format(time.RFC3339), Active: true,
		Image: []byte("image-bytes"), ImageMIME: "image/png", ImageAlt: "Black hole image", ImageSource: "https://commons.wikimedia.org/wiki/File:Black_hole.jpg",
	}
	links := []model.Link{{TargetTitle: "Target Article", Anchor: "target", Ordinal: 0}}
	id, err := st.UpsertArticle(ctx, ed.ID, source, links)
	if err != nil {
		t.Fatal(err)
	}
	if id == 0 {
		t.Fatal("no article id")
	}
	outgoing, err := st.OutgoingLinks(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(outgoing) != 1 || outgoing[0].TargetID != target.ID || outgoing[0].TargetSlug != "target-article" {
		t.Fatalf("outgoing links should resolve by title before bulk repair: %#v", outgoing)
	}

	if _, err := st.ResolveLinks(ctx, ed.ID); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetArticleBySlug(ctx, "black-hole")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Black Hole" || got.HTML == "" {
		t.Fatalf("unexpected article: %#v", got)
	}
	if string(got.Image) != "image-bytes" || got.ImageMIME != "image/png" || got.ImageAlt != "Black hole image" || got.ImageSource == "" {
		t.Fatalf("image metadata not preserved: %#v", got)
	}
	// Re-indexing an article without a new image must not erase the old one.
	got.Image = nil
	got.ImageMIME = ""
	got.ImageAlt = ""
	if _, err := st.UpsertArticle(ctx, ed.ID, &got, links); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolveLinks(ctx, ed.ID); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetArticleBySlug(ctx, "black-hole")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Image) != "image-bytes" {
		t.Fatalf("existing image was erased: %#v", got)
	}

	res, err := st.Search(ctx, ed.ID, search.Query("event horizon"), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Title != "Black Hole" {
		t.Fatalf("unexpected search results: %#v", res)
	}

	back, err := st.Backlinks(ctx, target.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 1 || back[0].Title != "Black Hole" {
		t.Fatalf("unexpected backlinks: %#v", back)
	}

	on, err := st.ToggleBookmark(ctx, id)
	if err != nil || !on {
		t.Fatalf("bookmark toggle: %v %v", on, err)
	}
	if err := st.RecordView(ctx, id); err != nil {
		t.Fatal(err)
	}
	hist, err := st.History(ctx, 10)
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %#v %v", hist, err)
	}
	stats, err := st.Stats(ctx, ed)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Articles != 2 || stats.Bookmarks != 1 || stats.Links == 0 {
		t.Fatalf("unexpected stats: %#v", stats)
	}
	if err := st.Integrity(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSlugify(t *testing.T) {
	if got := Slugify("The Quick Brown Fox!"); got != "the-quick-brown-fox" {
		t.Fatalf("got %q", got)
	}
	if got := Slugify("C++"); got != "c" {
		t.Fatalf("got %q", got)
	}
}

func TestSnippetNormalizeAndReindex(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "snippet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{
		EditionID: ed.ID, Title: "Table Article", Slug: "table-article",
		HTML:    `<div class="mw-parser-output"><table class="infobox"><tr><td>Table junk value</td></tr></table><p>Useful prose about a country.</p></div>`,
		Text:    "Table junk value\n\nUseful prose about a country.\nMore prose.",
		Summary: "Useful prose.", WordCount: 7, Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if _, err := st.UpsertArticle(ctx, ed.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	res, err := st.Search(ctx, ed.ID, `"junk"`, 10, 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("pre-reindex search: %#v %v", res, err)
	}
	if strings.Contains(res[0].Snippet, "\n") {
		t.Fatalf("snippet contains newline: %q", res[0].Snippet)
	}
	if _, err := st.Reindex(ctx, ed.ID, nil); err != nil {
		t.Fatal(err)
	}
	res, err = st.Search(ctx, ed.ID, `"junk"`, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Fatalf("table text still searchable after reindex: %#v", res)
	}
	res, err = st.Search(ctx, ed.ID, `"prose"`, 10, 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("prose missing after reindex: %#v %v", res, err)
	}
}

func TestRetryBusy(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "retry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	attempts := 0
	err = st.retry(context.Background(), func() error {
		attempts++
		if attempts < 3 {
			return errors.New("database is locked (5)")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("retry result err=%v attempts=%d", err, attempts)
	}
	if !IsBusyError(errors.New("database is locked (5)")) {
		t.Fatal("IsBusyError did not detect lock")
	}
}

func TestArticleRevisions(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "revs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{
		EditionID: ed.ID, Title: "Revision Test", Slug: "revision-test", RevisionID: 123,
		HTML: `<div class="mw-parser-output"><p>Text.</p></div>`, Text: "Text.", Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if _, err := st.UpsertArticle(ctx, ed.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	revs, err := st.ArticleRevisions(ctx, ed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if revs["revision test"] != 123 {
		t.Fatalf("revisions = %#v", revs)
	}
}

func TestCollections(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "collections.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{
		EditionID: ed.ID, Title: "Collected", Slug: "collected",
		HTML: `<div class="mw-parser-output"><p>Text.</p></div>`, Text: "Text.", Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	id, err := st.UpsertArticle(ctx, ed.ID, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddToCollection(ctx, "Emergency", id); err != nil {
		t.Fatal(err)
	}
	cs, err := st.Collections(ctx)
	if err != nil || len(cs) != 1 || cs[0].Name != "Emergency" || cs[0].Count != 1 {
		t.Fatalf("collections: %#v %v", cs, err)
	}
	items, err := st.CollectionItems(ctx, "Emergency")
	if err != nil || len(items) != 1 || items[0].Title != "Collected" {
		t.Fatalf("items: %#v %v", items, err)
	}
	if err := st.RemoveFromCollection(ctx, "Emergency", id); err != nil {
		t.Fatal(err)
	}
	items, _ = st.CollectionItems(ctx, "Emergency")
	if len(items) != 0 {
		t.Fatalf("remove failed: %#v", items)
	}
}

func TestMigrateImageSourceColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migrate.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`ALTER TABLE articles DROP COLUMN image_source`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if !st2.hasColumn("articles", "image_source") {
		t.Fatal("image_source column was not restored")
	}
}

func TestActiveEditionAndBackup(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "lib.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	one, _ := st.GetOrCreateEdition(ctx, "one", "en", "api", "", "{}")
	if err := st.SetActiveEdition(ctx, one.Name); err != nil {
		t.Fatal(err)
	}
	active, err := st.ActiveEdition(ctx)
	if err != nil || active.Name != "one" {
		t.Fatalf("active edition: %#v %v", active, err)
	}
	backup := filepath.Join(dir, "backup.db")
	if err := st.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st2, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	eds, err := st2.ListEditions(ctx)
	if err != nil || len(eds) != 1 || eds[0].Name != "one" {
		t.Fatalf("backup editions: %#v %v", eds, err)
	}
}

func TestSearchFiltersAndHistory(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{
		EditionID: ed.ID, Title: "Filtered Article", Slug: "filtered-article",
		HTML: `<div class="mw-parser-output"><p>Unique body phrase.</p></div>`,
		Text: "Unique body phrase.", Active: true, FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	id, err := st.UpsertArticle(ctx, ed.ID, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ToggleBookmark(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordView(ctx, id); err != nil {
		t.Fatal(err)
	}
	res, err := st.SearchAdvanced(ctx, ed.ID, `"unique"`, "", SearchFilter{Bookmarked: true, RecentDays: 7}, 10, 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("filtered search: %#v %v", res, err)
	}
	if err := st.RecordSearch(ctx, "unique phrase"); err != nil {
		t.Fatal(err)
	}
	recent, err := st.RecentSearches(ctx, 5)
	if err != nil || len(recent) != 1 || recent[0] != "unique phrase" {
		t.Fatalf("recent searches: %#v %v", recent, err)
	}
}

func TestRelatedArticlesAndBookmarkMetadata(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "related.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	mk := func(title, slug string) *model.Article {
		return &model.Article{EditionID: ed.ID, Title: title, Slug: slug,
			HTML: `<div class="mw-parser-output"><p>` + title + `</p></div>`, Text: title, Active: true,
			FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	target := mk("Shared Target", "shared-target")
	tid, _ := st.UpsertArticle(ctx, ed.ID, target, nil)
	aID, _ := st.UpsertArticle(ctx, ed.ID, mk("Article A", "article-a"), []model.Link{{TargetTitle: "Shared Target"}})
	st.UpsertArticle(ctx, ed.ID, mk("Article B", "article-b"), []model.Link{{TargetTitle: "Shared Target"}})
	st.ResolveLinks(ctx, ed.ID)
	related, err := st.RelatedArticles(ctx, aID, 5)
	if err != nil || len(related) != 1 || related[0].Title != "Article B" {
		t.Fatalf("related: %#v %v", related, err)
	}
	if err := st.SetBookmark(ctx, aID, "Emergency", "Check this"); err != nil {
		t.Fatal(err)
	}
	bm, err := st.Bookmarks(ctx)
	if err != nil || len(bm) != 1 || bm[0].Folder != "Emergency" || bm[0].Note != "Check this" {
		t.Fatalf("bookmark metadata: %#v %v", bm, err)
	}
	_ = tid
}

func TestFuzzyAndCollectionSearch(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fuzzy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{EditionID: ed.ID, Title: "Netflix", Slug: "netflix",
		HTML: `<div class="mw-parser-output"><p>Streaming service.</p></div>`, Text: "Streaming service.", Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	id, _ := st.UpsertArticle(ctx, ed.ID, a, nil)
	if err := st.AddToCollection(ctx, "Emergency", id); err != nil {
		t.Fatal(err)
	}
	fuzzy, err := st.FuzzyTitles(ctx, ed.ID, "netflx", 5)
	if err != nil || len(fuzzy) != 1 || fuzzy[0].Title != "Netflix" {
		t.Fatalf("fuzzy: %#v %v", fuzzy, err)
	}
	res, err := st.SearchAdvanced(ctx, ed.ID, `"streaming"`, "", SearchFilter{Collection: "Emergency"}, 5, 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("collection search: %#v %v", res, err)
	}
}

func TestSavedSearches(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "saved.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.SaveSearch(ctx, "title:netflix"); err != nil {
		t.Fatal(err)
	}
	terms, err := st.SavedSearches(ctx)
	if err != nil || len(terms) != 1 || terms[0] != "title:netflix" {
		t.Fatalf("saved: %#v %v", terms, err)
	}
	if err := st.RemoveSavedSearch(ctx, "title:netflix"); err != nil {
		t.Fatal(err)
	}
	terms, _ = st.SavedSearches(ctx)
	if len(terms) != 0 {
		t.Fatalf("saved removal failed: %#v", terms)
	}
}
