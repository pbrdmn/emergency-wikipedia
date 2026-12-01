package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pbrdmn/emergency-wikipedia/internal/export"
	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
	"github.com/pbrdmn/emergency-wikipedia/internal/search"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

type Library struct {
	Store *store.Store
	Lang  string
}

func New(st *store.Store, lang string) *Library {
	if lang == "" {
		lang = "en"
	}
	return &Library{Store: st, Lang: lang}
}

type ArticleView struct {
	Article    model.Article
	TOC        []render.Heading
	Backlinks  []model.Backlink
	Related    []model.Backlink
	Bookmarked bool
	HasImage   bool
}

func (l *Library) Edition(ctx context.Context) (model.Edition, error) {
	ed, err := l.Store.ActiveEdition(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return l.Store.GetOrCreateEdition(ctx, "default", l.Lang, "local", "", "{}")
	}
	return ed, err
}

func (l *Library) ViewBySlug(ctx context.Context, slug string) (ArticleView, error) {
	a, err := l.Store.GetArticleBySlug(ctx, slug)
	if err != nil {
		return ArticleView{}, err
	}
	return l.view(ctx, a)
}

func (l *Library) ViewByTitle(ctx context.Context, title string) (ArticleView, error) {
	a, err := l.Store.GetArticleByTitle(ctx, title)
	if err != nil {
		return ArticleView{}, err
	}
	return l.view(ctx, a)
}

func (l *Library) ViewByID(ctx context.Context, id int64) (ArticleView, error) {
	a, err := l.Store.GetArticleByID(ctx, id)
	if err != nil {
		return ArticleView{}, err
	}
	return l.view(ctx, a)
}

func (l *Library) view(ctx context.Context, a model.Article) (ArticleView, error) {
	bl, err := l.Store.Backlinks(ctx, a.ID, 100)
	if err != nil {
		return ArticleView{}, err
	}
	bm, err := l.Store.IsBookmarked(ctx, a.ID)
	if err != nil {
		return ArticleView{}, err
	}
	related, _ := l.Store.RelatedArticles(ctx, a.ID, 8)
	return ArticleView{Article: a, TOC: render.ExtractTOC(a.HTML), Backlinks: bl, Related: related, Bookmarked: bm, HasImage: len(a.Image) > 0}, nil
}

func (l *Library) Search(ctx context.Context, q string, limit, offset int) ([]model.SearchResult, error) {
	ed, err := l.Edition(ctx)
	if err != nil {
		return nil, err
	}
	body, title, filter := search.ParseFilters(q)
	match := search.Query(body)
	if title != "" {
		title = strings.TrimSpace(title)
	}
	if match == "" && title == "" {
		return l.Store.SuggestTitles(ctx, ed.ID, strings.TrimSpace(q), limit)
	}
	res, err := l.Store.SearchAdvanced(ctx, ed.ID, match, title, store.SearchFilter{
		TitleOnly: filter.TitleOnly, Bookmarked: filter.Bookmarked, RecentDays: filter.RecentDays, Folder: filter.Folder,
	}, limit, offset)
	if err != nil {
		return nil, err
	}
	if len(res) == 0 && offset == 0 && title == "" {
		if fuzzy, err := l.Store.FuzzyTitles(ctx, ed.ID, strings.TrimSpace(body), limit); err == nil && len(fuzzy) > 0 {
			return fuzzy, nil
		}
		return l.Store.SuggestTitles(ctx, ed.ID, strings.TrimSpace(body), limit)
	}
	_ = l.Store.RecordSearch(ctx, q)
	return res, nil
}

func (l *Library) RecentSearches(ctx context.Context, limit int) ([]string, error) {
	return l.Store.RecentSearches(ctx, limit)
}

func (l *Library) Suggest(ctx context.Context, q string, limit int) ([]model.SearchResult, error) {
	ed, err := l.Edition(ctx)
	if err != nil {
		return nil, err
	}
	return l.Store.SuggestTitles(ctx, ed.ID, q, limit)
}

func (l *Library) Popular(ctx context.Context, limit int) ([]model.SearchResult, error) {
	ed, err := l.Edition(ctx)
	if err != nil {
		return nil, err
	}
	return l.Store.Popular(ctx, ed.ID, limit)
}

func (l *Library) Random(ctx context.Context) (ArticleView, error) {
	ed, err := l.Edition(ctx)
	if err != nil {
		return ArticleView{}, err
	}
	a, err := l.Store.Random(ctx, ed.ID)
	if err != nil {
		return ArticleView{}, err
	}
	return l.view(ctx, a)
}

func (l *Library) ToggleBookmark(ctx context.Context, id int64) (bool, error) {
	return l.Store.ToggleBookmark(ctx, id)
}

func (l *Library) BookmarkBySlug(ctx context.Context, slug string) (bool, error) {
	a, err := l.Store.GetArticleBySlug(ctx, slug)
	if err != nil {
		return false, err
	}
	return l.Store.ToggleBookmark(ctx, a.ID)
}

func (l *Library) Bookmarks(ctx context.Context) ([]store.Bookmark, error) {
	return l.Store.Bookmarks(ctx)
}

func (l *Library) History(ctx context.Context, limit int) ([]store.HistoryEntry, error) {
	return l.Store.History(ctx, limit)
}

func (l *Library) RecordView(ctx context.Context, id int64) error {
	return l.Store.RecordView(ctx, id)
}

func (l *Library) Stats(ctx context.Context) (model.Stats, error) {
	ed, err := l.Edition(ctx)
	if err != nil {
		return model.Stats{}, err
	}
	return l.Store.Stats(ctx, ed)
}

func (l *Library) Export(ctx context.Context, slug, format string) ([]byte, string, error) {
	a, err := l.Store.GetArticleBySlug(ctx, slug)
	if err != nil {
		return nil, "", err
	}
	return export.Render(a, format)
}

func (l *Library) ExportTitle(ctx context.Context, title, format string) ([]byte, string, error) {
	a, err := l.Store.GetArticleByTitle(ctx, title)
	if err != nil {
		return nil, "", err
	}
	return export.Render(a, format)
}

// ExportFolder exports all articles in a folder, including subfolders.
func (l *Library) ExportFolder(ctx context.Context, path, format string) ([]byte, string, error) {
	ids, err := l.Store.FolderIDsForPath(ctx, path)
	if err != nil {
		return nil, "", err
	}
	if len(ids) == 0 {
		return nil, "", fmt.Errorf("folder %q does not exist", path)
	}
	var items []store.Bookmark
	for _, id := range ids {
		entries, err := l.Store.FolderEntries(ctx, id, false)
		if err != nil {
			return nil, "", err
		}
		items = append(items, entries...)
	}
	if len(items) == 0 {
		return nil, "", fmt.Errorf("folder %q is empty", path)
	}
	var articles []model.Article
	for _, item := range items {
		a, err := l.Store.GetArticleByID(ctx, item.ID)
		if err != nil {
			return nil, "", err
		}
		articles = append(articles, a)
	}
	name := path
	if name == "" {
		name = "Bookmarks"
	}
	return export.RenderFolder(name, articles, format)
}

func (l *Library) Markdown(ctx context.Context, id int64) (string, error) {
	a, err := l.Store.GetArticleByID(ctx, id)
	if err != nil {
		return "", err
	}
	return export.Markdown(a)
}

func (l *Library) ResolveMissing(ctx context.Context, title string) (model.Article, error) {
	a, err := l.Store.GetArticleByTitle(ctx, title)
	if err != nil {
		return a, fmt.Errorf("article %q is not in this offline edition", title)
	}
	return a, nil
}

func (l *Library) Image(ctx context.Context, id int64) ([]byte, string, error) {
	return l.Store.GetArticleImage(ctx, id)
}
