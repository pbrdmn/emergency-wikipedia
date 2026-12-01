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

func TestBookmarkTree(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "bookmarks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	mk := func(title, slug string) int64 {
		a := &model.Article{
			EditionID: ed.ID, Title: title, Slug: slug,
			HTML: `<div class="mw-parser-output"><p>Text.</p></div>`, Text: "Text.", Active: true,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
		}
		id, err := st.UpsertArticle(ctx, ed.ID, a, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := mk("CPR", "cpr")
	b := mk("Airway", "airway")

	emergency, err := st.EnsureFolderPath(ctx, "Emergency medicine/CPR")
	if err != nil {
		t.Fatal(err)
	}
	airway, err := st.EnsureFolderPath(ctx, "Emergency medicine/Airway")
	if err != nil {
		t.Fatal(err)
	}
	if emergency == airway {
		t.Fatal("distinct paths shared a folder")
	}
	entryA, err := st.AddBookmarkEntry(ctx, a, emergency, "adult")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBookmarkEntry(ctx, a, airway, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBookmarkEntry(ctx, b, emergency, ""); err != nil {
		t.Fatal(err)
	}
	// The same article may be placed in multiple folders.
	bm, err := st.Bookmarks(ctx)
	if err != nil || len(bm) != 3 {
		t.Fatalf("bookmarks: %#v %v", bm, err)
	}
	path, _ := st.FolderPath(ctx, emergency)
	if path != "Emergency medicine/CPR" {
		t.Fatalf("path = %q", path)
	}
	ids, err := st.FolderIDsForPath(ctx, "Emergency medicine")
	if err != nil || len(ids) != 3 {
		t.Fatalf("folder ids: %#v %v", ids, err)
	}
	items, err := st.FolderEntries(ctx, ids[0], true)
	if err != nil || len(items) != 3 {
		t.Fatalf("recursive entries: %#v %v", items, err)
	}

	// Reordering swaps positions.
	if err := st.MoveBookmarkEntryUp(ctx, entryA); err != nil {
		t.Fatal(err)
	}
	items, _ = st.FolderEntries(ctx, emergency, false)
	if len(items) != 2 || items[0].ID != a {
		t.Fatalf("reorder failed: %#v", items)
	}

	// Moving a placement merges when the article is already in the target.
	if err := st.MoveBookmarkEntry(ctx, entryA, airway); err != nil {
		t.Fatal(err)
	}
	items, _ = st.FolderEntries(ctx, airway, false)
	if len(items) != 1 || items[0].ID != a {
		t.Fatalf("move failed: %#v", items)
	}

	// Folder ordering and moves.
	root, _ := st.EnsureFolderPath(ctx, "Root")
	if err := st.MoveFolder(ctx, airway, root); err != nil {
		t.Fatal(err)
	}
	movedPath, _ := st.FolderPath(ctx, airway)
	if movedPath != "Root/Airway" {
		t.Fatalf("move folder path = %q", movedPath)
	}
	if err := st.MoveFolder(ctx, root, airway); err == nil {
		t.Fatal("expected cycle prevention error")
	}
	if err := st.RenameFolder(ctx, root, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.FolderPath(ctx, root); got != "Renamed" {
		t.Fatalf("rename path = %q", got)
	}

	// Non-recursive delete refuses a non-empty folder; recursive deletes the
	// folder, its subfolders and their placements.
	if err := st.DeleteFolder(ctx, root, false); err == nil {
		t.Fatal("expected non-empty delete error")
	}
	if err := st.DeleteFolder(ctx, root, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.FolderPath(ctx, airway); got != "" {
		t.Fatalf("descendant survived delete: %q", got)
	}
}

func TestMigrateBookmarkTree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ed, _ := st.GetOrCreateEdition(ctx, "default", "en", "api", "", "{}")
	a := &model.Article{EditionID: ed.ID, Title: "Migrated", Slug: "migrated", HTML: `<p>Text.</p>`, Text: "Text.", Active: true,
		FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	id, err := st.UpsertArticle(ctx, ed.ID, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`CREATE TABLE bookmarks (
		article_id INTEGER PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE,
		note TEXT NOT NULL DEFAULT '', folder TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`CREATE TABLE collections (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, created_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`CREATE TABLE collection_items (collection_id INTEGER NOT NULL, article_id INTEGER NOT NULL, added_at TEXT NOT NULL, PRIMARY KEY(collection_id, article_id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO bookmarks(article_id,note,folder,created_at) VALUES(?,?,?,?)`, id, "legacy note", "Legacy", "2020-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO collections(id,name,created_at) VALUES(1,'Emergency','2020-01-02T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO collection_items(collection_id,article_id,added_at) VALUES(1,?,'2020-01-03T00:00:00Z')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.hasTable("bookmarks") || st.hasTable("collections") || st.hasTable("collection_items") {
		t.Fatal("legacy tables were not dropped")
	}
	bm, err := st.Bookmarks(ctx)
	if err != nil || len(bm) != 2 {
		t.Fatalf("migrated bookmarks: %#v %v", bm, err)
	}
	byFolder := map[string]Bookmark{}
	for _, b := range bm {
		byFolder[b.Folder] = b
	}
	if got, ok := byFolder["Legacy"]; !ok || got.Note != "legacy note" || got.CreatedAt != "2020-01-01T00:00:00Z" {
		t.Fatalf("legacy bookmark: %#v", byFolder)
	}
	if got, ok := byFolder["Emergency"]; !ok || got.CreatedAt != "2020-01-03T00:00:00Z" {
		t.Fatalf("collection bookmark: %#v", byFolder)
	}
	matches, _ := filepath.Glob(path + ".bak-v6-*")
	if len(matches) == 0 {
		t.Fatal("migration backup not created")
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
	folderID, err := st.EnsureFolderPath(ctx, "Emergency")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddBookmarkEntry(ctx, id, folderID, ""); err != nil {
		t.Fatal(err)
	}
	fuzzy, err := st.FuzzyTitles(ctx, ed.ID, "netflx", 5)
	if err != nil || len(fuzzy) != 1 || fuzzy[0].Title != "Netflix" {
		t.Fatalf("fuzzy: %#v %v", fuzzy, err)
	}
	res, err := st.SearchAdvanced(ctx, ed.ID, `"streaming"`, "", SearchFilter{Folder: "Emergency"}, 5, 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("folder search: %#v %v", res, err)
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
