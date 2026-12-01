package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	sqlite "modernc.org/sqlite"

	"github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
)

//go:embed schema.sql
var schemaSQL string

var (
	zstdEnc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	zstdDec, _ = zstd.NewReader(nil)
)

type Store struct {
	db      *sql.DB
	dbPath  string
	writeMu sync.Mutex
}

func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	dsn := path
	if path != ":memory:" {
		dsn = "file:" + path + "?_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	s := &Store{db: db, dbPath: path}
	if err := s.db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" {
		_, _ = s.db.Exec(`PRAGMA journal_mode=WAL`)
		_, _ = s.db.Exec(`PRAGMA synchronous=NORMAL`)
	}
	_, _ = s.db.Exec(`PRAGMA busy_timeout=30000`)
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	var version int
	_ = s.db.QueryRow(`PRAGMA user_version`).Scan(&version)
	if version < 2 {
		_, _ = s.db.Exec(`DROP TRIGGER IF EXISTS articles_ai`)
		_, _ = s.db.Exec(`DROP TRIGGER IF EXISTS articles_ad`)
		_, _ = s.db.Exec(`DROP TRIGGER IF EXISTS articles_au`)
		_, _ = s.db.Exec(`DROP TABLE IF EXISTS articles_fts`)
	}
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	// Ensure late additions to the articles table exist even for databases
	// created by older releases. This is intentionally idempotent.
	for _, col := range []struct{ name, def string }{
		{"image", "BLOB"},
		{"image_mime", "TEXT NOT NULL DEFAULT ''"},
		{"image_alt", "TEXT NOT NULL DEFAULT ''"},
		{"image_source", "TEXT NOT NULL DEFAULT ''"},
		{"image_author", "TEXT NOT NULL DEFAULT ''"},
		{"image_license", "TEXT NOT NULL DEFAULT ''"},
		{"image_license_url", "TEXT NOT NULL DEFAULT ''"},
	} {
		if !s.hasColumn("articles", col.name) {
			if _, err := s.db.Exec(fmt.Sprintf("ALTER TABLE articles ADD COLUMN %s %s", col.name, col.def)); err != nil {
				return fmt.Errorf("migrate articles.%s: %w", col.name, err)
			}
		}
	}
	if !s.hasColumn("bookmarks", "folder") {
		_, _ = s.db.Exec(`ALTER TABLE bookmarks ADD COLUMN folder TEXT NOT NULL DEFAULT ''`)
	}
	_, _ = s.db.Exec(`PRAGMA user_version = 6`)
	return nil
}

func (s *Store) hasColumn(table, column string) bool {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == column {
			return true
		}
	}
	return false
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func (s *Store) DBPath() string { return s.dbPath }

// IsBusyError reports whether an error is a transient SQLite lock.
func IsBusyError(err error) bool {
	if err == nil {
		return false
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code()
		return code == 5 || code == 6
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func (s *Store) retry(ctx context.Context, op func() error) error {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		err = op()
		if err == nil || !IsBusyError(err) {
			return err
		}
		delay := time.Duration(100*(attempt+1)) * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return err
}

func (s *Store) Integrity(ctx context.Context) error {
	var result string
	if err := s.db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("sqlite integrity check: %s", result)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM articles_fts`).Scan(&n); err != nil {
		return fmt.Errorf("fts check: %w", err)
	}
	return nil
}

func (s *Store) GetOrCreateEdition(ctx context.Context, name, lang, source, sourceRef, params string) (model.Edition, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `INSERT INTO editions(name,language,source,source_ref,created_at,params)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET language=excluded.language, source=excluded.source,
		source_ref=excluded.source_ref, params=excluded.params`, name, lang, source, sourceRef, now, params)
	if err != nil {
		return model.Edition{}, err
	}
	return s.EditionByName(ctx, name)
}

func (s *Store) EditionByName(ctx context.Context, name string) (model.Edition, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,name,language,source,source_ref,snapshot_at,created_at,status,article_count,params FROM editions WHERE name=?`, name)
	return scanEdition(row)
}

func (s *Store) ActiveEdition(ctx context.Context) (model.Edition, error) {
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM settings WHERE key='active_edition'`).Scan(&id); err == nil {
		row := s.db.QueryRowContext(ctx, `SELECT id,name,language,source,source_ref,snapshot_at,created_at,status,article_count,params FROM editions WHERE id=?`, id)
		if e, err := scanEdition(row); err == nil {
			return e, nil
		}
	}
	return s.LatestEdition(ctx)
}

func (s *Store) SetActiveEdition(ctx context.Context, name string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM editions WHERE name=?`, name).Scan(&id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('active_edition',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprintf("%d", id))
	return err
}

func (s *Store) ListEditions(ctx context.Context) ([]model.Edition, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,language,source,source_ref,snapshot_at,created_at,status,article_count,params FROM editions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Edition
	for rows.Next() {
		e, err := scanEdition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) DeleteEdition(ctx context.Context, name string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM editions WHERE name=?`, name)
	return err
}

func (s *Store) LatestEdition(ctx context.Context) (model.Edition, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,name,language,source,source_ref,snapshot_at,created_at,status,article_count,params FROM editions ORDER BY created_at DESC, id DESC LIMIT 1`)
	return scanEdition(row)
}

func scanEdition(row interface{ Scan(...any) error }) (model.Edition, error) {
	var e model.Edition
	err := row.Scan(&e.ID, &e.Name, &e.Language, &e.Source, &e.SourceRef, &e.SnapshotAt, &e.CreatedAt, &e.Status, &e.ArticleCount, &e.Params)
	if errors.Is(err, sql.ErrNoRows) {
		return e, err
	}
	return e, err
}

func (s *Store) SetEditionStatus(ctx context.Context, id int64, status string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE editions SET status=?, snapshot_at=COALESCE(NULLIF(snapshot_at,''),?) WHERE id=?`, status, time.Now().UTC().Format(time.RFC3339), id)
	return err
}

func (s *Store) RefreshEditionCounts(ctx context.Context, id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE editions SET article_count=(SELECT count(*) FROM articles WHERE edition_id=? AND active=1) WHERE id=?`, id, id)
	return err
}

func (s *Store) ArticleRevisions(ctx context.Context, editionID int64) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT title,revision_id FROM articles WHERE edition_id=?`, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var title string
		var rev int64
		if err := rows.Scan(&title, &rev); err != nil {
			return nil, err
		}
		out[strings.ToLower(title)] = rev
	}
	return out, rows.Err()
}

func (s *Store) KnownTitleSlugs(ctx context.Context, editionID int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT title,slug FROM articles WHERE edition_id=?`, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]string)
	for rows.Next() {
		var t, sl string
		if err := rows.Scan(&t, &sl); err != nil {
			return nil, err
		}
		m[strings.ToLower(t)] = sl
	}
	return m, rows.Err()
}

func (s *Store) SlugForTitle(ctx context.Context, editionID int64, title string) (string, error) {
	var slug string
	err := s.db.QueryRowContext(ctx, `SELECT slug FROM articles WHERE edition_id=? AND title=? COLLATE NOCASE`, editionID, title).Scan(&slug)
	return slug, err
}

// UpsertArticle stores an article and its outbound links. It preserves the row
// id when the title already exists so bookmarks and history survive updates.
func (s *Store) UpsertArticle(ctx context.Context, editionID int64, a *model.Article, links []model.Link) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var id int64
	err := s.retry(ctx, func() error {
		var err error
		id, err = s.upsertArticle(ctx, editionID, a, links)
		return err
	})
	return id, err
}

func (s *Store) upsertArticle(ctx context.Context, editionID int64, a *model.Article, links []model.Link) (int64, error) {
	if a.Slug == "" {
		a.Slug = Slugify(a.Title)
	}
	// Make the slug unique for this edition without changing it on updates.
	var existingID int64
	var existingTitle string
	err := s.db.QueryRowContext(ctx, `SELECT id,title FROM articles WHERE edition_id=? AND slug=?`, editionID, a.Slug).Scan(&existingID, &existingTitle)
	if err == nil && !strings.EqualFold(existingTitle, a.Title) {
		suffix := fmt.Sprintf("-%d", a.PageID)
		if a.PageID == 0 {
			suffix = fmt.Sprintf("-%d", time.Now().UnixNano())
		}
		a.Slug += suffix
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	htmlz := zstdEnc.EncodeAll([]byte(a.HTML), nil)
	if a.FetchedAt == "" {
		a.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `
		INSERT INTO articles(edition_id,pageid,title,slug,revision_id,revision_at,source_url,html,text,summary,word_count,rank,views,fetched_at,active,image,image_mime,image_alt,image_source,image_author,image_license,image_license_url)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(edition_id,title) DO UPDATE SET
			pageid=excluded.pageid, slug=excluded.slug, revision_id=excluded.revision_id,
			revision_at=excluded.revision_at, source_url=excluded.source_url, html=excluded.html,
			text=excluded.text, summary=excluded.summary, word_count=excluded.word_count,
			rank=excluded.rank, views=excluded.views, fetched_at=excluded.fetched_at, active=1,
			image=CASE WHEN excluded.image IS NULL THEN articles.image ELSE excluded.image END,
			image_mime=CASE WHEN excluded.image IS NULL THEN articles.image_mime ELSE excluded.image_mime END,
			image_alt=CASE WHEN excluded.image IS NULL THEN articles.image_alt ELSE excluded.image_alt END,
			image_source=CASE WHEN excluded.image IS NULL THEN articles.image_source ELSE excluded.image_source END,
			image_author=CASE WHEN excluded.image IS NULL THEN articles.image_author ELSE excluded.image_author END,
			image_license=CASE WHEN excluded.image IS NULL THEN articles.image_license ELSE excluded.image_license END,
			image_license_url=CASE WHEN excluded.image IS NULL THEN articles.image_license_url ELSE excluded.image_license_url END
		RETURNING id`,
		editionID, a.PageID, a.Title, a.Slug, a.RevisionID, a.RevisionAt, a.SourceURL,
		htmlz, a.Text, a.Summary, a.WordCount, a.Rank, a.Views, a.FetchedAt, 1, nullableBytes(a.Image), a.ImageMIME, a.ImageAlt, a.ImageSource, a.ImageAuthor, a.ImageLicense, a.ImageLicenseURL).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert article %q: %w", a.Title, err)
	}
	a.ID = id

	if _, err := s.db.ExecContext(ctx, `DELETE FROM links WHERE source_id=?`, id); err != nil {
		return 0, err
	}
	stmt, err := s.db.PrepareContext(ctx, `INSERT OR IGNORE INTO links(source_id,target_title,target_id,anchor,ordinal) VALUES(?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, l := range links {
		var targetID any
		if l.TargetID > 0 {
			targetID = l.TargetID
		}
		if _, err := stmt.ExecContext(ctx, id, l.TargetTitle, targetID, l.Anchor, l.Ordinal); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) ResolveLinks(ctx context.Context, editionID int64) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var affected int64
	err := s.retry(ctx, func() error {
		res, err := s.db.ExecContext(ctx, `
			UPDATE links SET target_id = (
				SELECT a.id FROM articles a
				WHERE a.edition_id=? AND a.title = links.target_title COLLATE NOCASE
				LIMIT 1
			)
			WHERE source_id IN (SELECT id FROM articles WHERE edition_id=?)`, editionID, editionID)
		if err != nil {
			return err
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	return affected, err
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (s *Store) ArticleTitles(ctx context.Context, editionID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT title FROM articles WHERE edition_id=? AND active=1 ORDER BY rank=0, rank, title`, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetArticleImageByTitle(ctx context.Context, editionID int64, title string, data []byte, mime, alt, source, author, license, licenseURL string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE articles SET image=?, image_mime=?, image_alt=?, image_source=?, image_author=?, image_license=?, image_license_url=? WHERE edition_id=? AND title=? COLLATE NOCASE`, data, mime, alt, source, author, license, licenseURL, editionID, title)
	return err
}

func (s *Store) GetArticleImage(ctx context.Context, id int64) ([]byte, string, error) {
	var data []byte
	var mime string
	err := s.db.QueryRowContext(ctx, `SELECT image,image_mime FROM articles WHERE id=?`, id).Scan(&data, &mime)
	return data, mime, err
}

func (s *Store) HasArticleTitle(ctx context.Context, editionID int64, title string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM articles WHERE edition_id=? AND title=? COLLATE NOCASE AND active=1`, editionID, title).Scan(&n)
	return n > 0, err
}

func (s *Store) GetArticleBySlug(ctx context.Context, slug string) (model.Article, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,edition_id,pageid,title,slug,revision_id,revision_at,source_url,html,text,summary,word_count,rank,views,fetched_at,active,image,image_mime,image_alt,image_source,image_author,image_license,image_license_url FROM articles WHERE slug=? ORDER BY edition_id DESC LIMIT 1`, slug)
	return scanArticle(row)
}

func (s *Store) GetArticleByTitle(ctx context.Context, title string) (model.Article, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,edition_id,pageid,title,slug,revision_id,revision_at,source_url,html,text,summary,word_count,rank,views,fetched_at,active,image,image_mime,image_alt,image_source,image_author,image_license,image_license_url FROM articles WHERE title=? COLLATE NOCASE ORDER BY edition_id DESC, active DESC LIMIT 1`, title)
	return scanArticle(row)
}

func (s *Store) GetArticleByID(ctx context.Context, id int64) (model.Article, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,edition_id,pageid,title,slug,revision_id,revision_at,source_url,html,text,summary,word_count,rank,views,fetched_at,active,image,image_mime,image_alt,image_source,image_author,image_license,image_license_url FROM articles WHERE id=?`, id)
	return scanArticle(row)
}

func scanArticle(row interface{ Scan(...any) error }) (model.Article, error) {
	var a model.Article
	var htmlz []byte
	var active int
	err := row.Scan(&a.ID, &a.EditionID, &a.PageID, &a.Title, &a.Slug, &a.RevisionID, &a.RevisionAt,
		&a.SourceURL, &htmlz, &a.Text, &a.Summary, &a.WordCount, &a.Rank, &a.Views, &a.FetchedAt, &active,
		&a.Image, &a.ImageMIME, &a.ImageAlt, &a.ImageSource, &a.ImageAuthor, &a.ImageLicense, &a.ImageLicenseURL)
	if err != nil {
		return a, err
	}
	html, err := zstdDec.DecodeAll(htmlz, nil)
	if err != nil {
		return a, fmt.Errorf("decompress article: %w", err)
	}
	a.HTML = string(html)
	a.Active = active != 0
	return a, nil
}

func (s *Store) Search(ctx context.Context, editionID int64, match string, limit, offset int) ([]model.SearchResult, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id,a.title,a.slug,a.word_count,
		       snippet(articles_fts, 1, char(1), char(2), '…', 28) AS snip,
		       bm25(articles_fts, 8.0, 1.0, 2.0) AS score
		FROM articles_fts
		JOIN articles a ON a.id = articles_fts.rowid
		WHERE articles_fts MATCH ? AND a.edition_id=? AND a.active=1
		ORDER BY score
		LIMIT ? OFFSET ?`, match, editionID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var r model.SearchResult
		var score float64
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount, &r.Snippet, &score); err != nil {
			return nil, err
		}
		r.Snippet = normalizeSnippet(r.Snippet)
		out = append(out, r)
	}
	return out, rows.Err()
}

type SearchFilter struct {
	TitleOnly  bool
	Bookmarked bool
	RecentDays int
	Collection string
}

func (s *Store) FuzzyTitles(ctx context.Context, editionID int64, q string, limit int) ([]model.SearchResult, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,slug,word_count FROM articles WHERE edition_id=? AND active=1`, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type hit struct {
		r    model.SearchResult
		dist int
	}
	var hits []hit
	threshold := len([]rune(q)) / 3
	if threshold < 2 {
		threshold = 2
	}
	for rows.Next() {
		var r model.SearchResult
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount); err != nil {
			return nil, err
		}
		d := levenshtein(q, strings.ToLower(r.Title))
		if d <= threshold {
			hits = append(hits, hit{r: r, dist: d})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].dist == hits[j].dist {
			return len(hits[i].r.Title) < len(hits[j].r.Title)
		}
		return hits[i].dist < hits[j].dist
	})
	if limit <= 0 || limit > len(hits) {
		limit = len(hits)
	}
	out := make([]model.SearchResult, limit)
	for i := 0; i < limit; i++ {
		out[i] = hits[i].r
		out[i].Snippet = "Did you mean: " + out[i].Title
	}
	return out, rows.Err()
}

func levenshtein(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}

func (s *Store) SearchAdvanced(ctx context.Context, editionID int64, match, titleQuery string, f SearchFilter, limit, offset int) ([]model.SearchResult, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if titleQuery != "" {
		like := "%" + titleQuery + "%"
		clauses := []string{"a.edition_id=?", "a.active=1", "a.title LIKE ? COLLATE NOCASE"}
		args := []any{editionID, like}
		if f.Bookmarked {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM bookmarks b WHERE b.article_id=a.id)")
		}
		if f.RecentDays > 0 {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM history h WHERE h.article_id=a.id AND h.last_viewed_at>=?)")
			args = append(args, time.Now().AddDate(0, 0, -f.RecentDays).UTC().Format(time.RFC3339))
		}
		if f.Collection != "" {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM collection_items ci JOIN collections c ON c.id=ci.collection_id WHERE ci.article_id=a.id AND c.name=? COLLATE NOCASE)")
			args = append(args, f.Collection)
		}
		args = append(args, limit, offset)
		rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.title,a.slug,a.word_count,a.title FROM articles a WHERE `+strings.Join(clauses, " AND ")+` ORDER BY length(a.title) LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []model.SearchResult
		for rows.Next() {
			var r model.SearchResult
			if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount, &r.Snippet); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	if match == "" {
		return nil, nil
	}
	joins := ""
	clauses := []string{"articles_fts MATCH ?", "a.edition_id=?", "a.active=1"}
	args := []any{match, editionID}
	if f.Bookmarked {
		joins += " JOIN bookmarks bm ON bm.article_id=a.id"
	}
	if f.RecentDays > 0 {
		joins += " JOIN history h ON h.article_id=a.id"
		clauses = append(clauses, "h.last_viewed_at>=?")
		args = append(args, time.Now().AddDate(0, 0, -f.RecentDays).UTC().Format(time.RFC3339))
	}
	if f.Collection != "" {
		joins += " JOIN collection_items ci ON ci.article_id=a.id JOIN collections c ON c.id=ci.collection_id"
		clauses = append(clauses, "c.name=? COLLATE NOCASE")
		args = append(args, f.Collection)
	}
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.title,a.slug,a.word_count,
		snippet(articles_fts, 1, char(1), char(2), '…', 28), bm25(articles_fts, 8.0, 1.0, 2.0)
		FROM articles_fts JOIN articles a ON a.id=articles_fts.rowid`+joins+`
		WHERE `+strings.Join(clauses, " AND ")+` ORDER BY bm25(articles_fts, 8.0, 1.0, 2.0) LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var r model.SearchResult
		var score float64
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount, &r.Snippet, &score); err != nil {
			return nil, err
		}
		r.Snippet = normalizeSnippet(r.Snippet)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RecordSearch(ctx context.Context, term string) error {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO search_history(term,last_used,uses) VALUES(?,?,1)
		ON CONFLICT(term) DO UPDATE SET last_used=excluded.last_used, uses=search_history.uses+1`,
		term, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) SaveSearch(ctx context.Context, term string) error {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO saved_searches(term,created_at) VALUES(?,?)`, term, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) RemoveSavedSearch(ctx context.Context, term string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM saved_searches WHERE term=?`, term)
	return err
}

func (s *Store) SavedSearches(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT term FROM saved_searches ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) RecentSearches(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `SELECT term FROM search_history ORDER BY last_used DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SuggestTitles(ctx context.Context, editionID int64, q string, limit int) ([]model.SearchResult, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	like := "%" + q + "%"
	prefix := q + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,title,slug,word_count FROM articles
		WHERE edition_id=? AND active=1 AND title LIKE ? COLLATE NOCASE
		ORDER BY CASE WHEN title LIKE ? COLLATE NOCASE THEN 0 ELSE 1 END, length(title)
		LIMIT ?`, editionID, like, prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var r model.SearchResult
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount); err != nil {
			return nil, err
		}
		r.Snippet = r.Title
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Backlinks(ctx context.Context, articleID int64, limit int) ([]model.Backlink, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT a.id,a.title,a.slug FROM links l
		JOIN articles a ON a.id=l.source_id
		WHERE l.target_id=? AND a.active=1
		ORDER BY a.rank=0, a.rank, a.title LIMIT ?`, articleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Backlink
	for rows.Next() {
		var b model.Backlink
		if err := rows.Scan(&b.ID, &b.Title, &b.Slug); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) OutgoingLinks(ctx context.Context, articleID int64) ([]model.Link, error) {
	// Resolve by title at read time as well as by target_id. This keeps link
	// navigation working when a large download was interrupted before its
	// final bulk link-resolution phase.
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.target_title, COALESCE(a.slug,''), COALESCE(a.id, l.target_id, 0), l.anchor, l.ordinal
		FROM links l
		JOIN articles src ON src.id=l.source_id
		LEFT JOIN articles a ON a.edition_id=src.edition_id AND a.title=l.target_title COLLATE NOCASE
		WHERE l.source_id=? ORDER BY l.ordinal, l.target_title`, articleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Link
	for rows.Next() {
		var l model.Link
		if err := rows.Scan(&l.TargetTitle, &l.TargetSlug, &l.TargetID, &l.Anchor, &l.Ordinal); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RepairLinks resolves every stored link target for all editions and refreshes
// edition counts. It is safe to run repeatedly.
func (s *Store) RepairLinks(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM editions`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var total int64
	for _, id := range ids {
		n, err := s.ResolveLinks(ctx, id)
		if err != nil {
			return total, err
		}
		total += n
		_ = s.RefreshEditionCounts(ctx, id)
	}
	return total, nil
}

func (s *Store) UnresolvedLinkCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM links WHERE target_id IS NULL`).Scan(&n)
	return n, err
}

func (s *Store) Popular(ctx context.Context, editionID int64, limit int) ([]model.SearchResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,title,slug,word_count FROM articles
		WHERE edition_id=? AND active=1
		ORDER BY CASE WHEN rank>0 THEN rank ELSE 1000000000 END, title LIMIT ?`, editionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var r model.SearchResult
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Random(ctx context.Context, editionID int64) (model.Article, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id FROM articles WHERE edition_id=? AND active=1 ORDER BY random() LIMIT 1`, editionID)
	var id int64
	if err := row.Scan(&id); err != nil {
		return model.Article{}, err
	}
	return s.GetArticleByID(ctx, id)
}

func (s *Store) ToggleBookmark(ctx context.Context, articleID int64) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmarks WHERE article_id=?`, articleID).Scan(&exists)
	if err != nil {
		return false, err
	}
	if exists > 0 {
		_, err = s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE article_id=?`, articleID)
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO bookmarks(article_id,created_at) VALUES(?,?)`, articleID, time.Now().UTC().Format(time.RFC3339))
	return true, err
}

func (s *Store) IsBookmarked(ctx context.Context, articleID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmarks WHERE article_id=?`, articleID).Scan(&n)
	return n > 0, err
}

type Bookmark struct {
	model.SearchResult
	CreatedAt string
	Folder    string
	Note      string
}

func (s *Store) SetBookmark(ctx context.Context, articleID int64, folder, note string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO bookmarks(article_id,note,folder,created_at) VALUES(?,?,?,?)
		ON CONFLICT(article_id) DO UPDATE SET note=excluded.note, folder=excluded.folder`, articleID, note, folder, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) RemoveBookmark(ctx context.Context, articleID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE article_id=?`, articleID)
	return err
}

func (s *Store) RelatedArticles(ctx context.Context, articleID int64, limit int) ([]model.Backlink, error) {
	if limit <= 0 {
		limit = 8
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id,a.title,a.slug,count(*) AS overlap
		FROM links l
		JOIN links l2 ON l2.target_id=l.target_id
		JOIN articles a ON a.id=l2.source_id
		WHERE l.source_id=? AND l.target_id IS NOT NULL AND a.id<>? AND a.active=1
		GROUP BY a.id ORDER BY overlap DESC, a.rank=0, a.rank, a.title LIMIT ?`, articleID, articleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Backlink
	for rows.Next() {
		var b model.Backlink
		var overlap int
		if err := rows.Scan(&b.ID, &b.Title, &b.Slug, &overlap); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) Bookmarks(ctx context.Context) ([]Bookmark, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id,a.title,a.slug,a.word_count,b.created_at,b.folder,b.note FROM bookmarks b
		JOIN articles a ON a.id=b.article_id ORDER BY b.folder, b.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bookmark
	for rows.Next() {
		var b Bookmark
		if err := rows.Scan(&b.ID, &b.Title, &b.Slug, &b.WordCount, &b.CreatedAt, &b.Folder, &b.Note); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

type HistoryEntry struct {
	model.SearchResult
	LastViewedAt string
	ViewCount    int
}

func (s *Store) RecordView(ctx context.Context, articleID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `INSERT INTO history(article_id,last_viewed_at,view_count) VALUES(?,?,1)
		ON CONFLICT(article_id) DO UPDATE SET last_viewed_at=excluded.last_viewed_at, view_count=history.view_count+1`, articleID, now)
	return err
}

func (s *Store) History(ctx context.Context, limit int) ([]HistoryEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id,a.title,a.slug,a.word_count,h.last_viewed_at,h.view_count FROM history h
		JOIN articles a ON a.id=h.article_id ORDER BY h.last_viewed_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var h HistoryEntry
		if err := rows.Scan(&h.ID, &h.Title, &h.Slug, &h.WordCount, &h.LastViewedAt, &h.ViewCount); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) Stats(ctx context.Context, edition model.Edition) (model.Stats, error) {
	st := model.Stats{Edition: edition, FTSAvailable: true}
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM articles WHERE edition_id=? AND active=1`, edition.ID).Scan(&st.Articles)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM links WHERE source_id IN (SELECT id FROM articles WHERE edition_id=?)`, edition.ID).Scan(&st.Links)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM links WHERE target_id IS NOT NULL AND source_id IN (SELECT id FROM articles WHERE edition_id=?)`, edition.ID).Scan(&st.Resolved)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmarks`).Scan(&st.Bookmarks)
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(word_count),0) FROM articles WHERE edition_id=? AND active=1`, edition.ID).Scan(&st.Words)
	if fi, err := os.Stat(s.dbPath); err == nil {
		st.DBBytes = fi.Size()
	}
	return st, nil
}

func (s *Store) SaveRemoteSearch(ctx context.Context, term string, resultsJSON string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO remote_searches(term,results_json,fetched_at) VALUES(?,?,?)
		ON CONFLICT(term) DO UPDATE SET results_json=excluded.results_json, fetched_at=excluded.fetched_at`,
		strings.ToLower(strings.TrimSpace(term)), resultsJSON, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) LoadRemoteSearch(ctx context.Context, term string) (string, string, error) {
	var js, at string
	err := s.db.QueryRowContext(ctx, `SELECT results_json,fetched_at FROM remote_searches WHERE term=?`, strings.ToLower(strings.TrimSpace(term))).Scan(&js, &at)
	return js, at, err
}

func (s *Store) CreateJob(ctx context.Context, editionID int64, kind string, sourceID int64, titles []string) (model.Job, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	payload, _ := json.Marshal(titles)
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `INSERT INTO jobs(edition_id,kind,source_id,status,total,payload,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		editionID, kind, sourceID, "queued", len(titles), string(payload), now, now)
	if err != nil {
		return model.Job{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.Job{}, err
	}
	return s.GetJob(ctx, id)
}

func (s *Store) GetJob(ctx context.Context, id int64) (model.Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,edition_id,kind,source_id,status,total,done,failed,error,payload,created_at,updated_at FROM jobs WHERE id=?`, id)
	return scanJob(row)
}

func (s *Store) RunningJobFor(ctx context.Context, sourceID int64, kind string) (model.Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,edition_id,kind,source_id,status,total,done,failed,error,payload,created_at,updated_at FROM jobs WHERE source_id=? AND kind=? AND status IN ('queued','running') ORDER BY id DESC LIMIT 1`, sourceID, kind)
	return scanJob(row)
}

func scanJob(row interface{ Scan(...any) error }) (model.Job, error) {
	var j model.Job
	err := row.Scan(&j.ID, &j.EditionID, &j.Kind, &j.SourceID, &j.Status, &j.Total, &j.Done, &j.Failed, &j.Error, &j.Payload, &j.CreatedAt, &j.UpdatedAt)
	return j, err
}

func (s *Store) UpdateJob(ctx context.Context, id int64, status string, done, failed int, errMsg string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?,done=?,failed=?,error=?,updated_at=? WHERE id=?`,
		status, done, failed, errMsg, time.Now().UTC().Format(time.RFC3339), id)
	return err
}

func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, id)
	return err
}

func (s *Store) MarkStaleJobs(ctx context.Context, olderThan time.Time) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status='interrupted', error=CASE WHEN error='' THEN 'service restarted before the job completed' ELSE error END, updated_at=? WHERE status IN ('queued','running') AND updated_at < ?`, time.Now().UTC().Format(time.RFC3339), olderThan.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) JobTitles(j model.Job) []string {
	var titles []string
	_ = json.Unmarshal([]byte(j.Payload), &titles)
	return titles
}

func (s *Store) AddToCollection(ctx context.Context, name string, articleID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO collections(name,created_at) VALUES(?,?) ON CONFLICT(name) DO NOTHING`, name, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM collections WHERE name=?`, name).Scan(&id); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO collection_items(collection_id,article_id,added_at) VALUES(?,?,?)`, id, articleID, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) DeleteCollection(ctx context.Context, name string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM collections WHERE name=?`, name)
	return err
}

func (s *Store) RemoveFromCollection(ctx context.Context, name string, articleID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id=(SELECT id FROM collections WHERE name=?) AND article_id=?`, name, articleID)
	return err
}

func (s *Store) Collections(ctx context.Context) ([]model.Collection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.name,c.created_at,count(ci.article_id) FROM collections c LEFT JOIN collection_items ci ON ci.collection_id=c.id GROUP BY c.id ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Collection
	for rows.Next() {
		var c model.Collection
		if err := rows.Scan(&c.ID, &c.Name, &c.CreatedAt, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CollectionItems(ctx context.Context, name string) ([]model.SearchResult, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.title,a.slug,a.word_count FROM collection_items ci JOIN collections c ON c.id=ci.collection_id JOIN articles a ON a.id=ci.article_id WHERE c.name=? ORDER BY ci.added_at, a.title`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var r model.SearchResult
		if err := rows.Scan(&r.ID, &r.Title, &r.Slug, &r.WordCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CountRunningJobs(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE status IN ('queued','running')`).Scan(&n)
	return n, err
}

func (s *Store) RecentJobs(ctx context.Context, limit int) ([]model.Job, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,edition_id,kind,source_id,status,total,done,failed,error,payload,created_at,updated_at FROM jobs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func normalizeSnippet(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	out := strings.Join(strings.Fields(s), " ")
	r := []rune(out)
	if len(r) > 320 {
		out = string(r[:319]) + "…"
	}
	return out
}

// Reindex rebuilds searchable prose for an edition from stored cleaned HTML.
// It is used to remove table/infobox noise from libraries built before prose
// extraction was tightened.
func (s *Store) Reindex(ctx context.Context, editionID int64, progress func(done, total int)) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM articles WHERE edition_id=?`, editionID)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	stmt, err := s.db.PrepareContext(ctx, `UPDATE articles SET text=? WHERE id=?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for i, id := range ids {
		a, err := s.GetArticleByID(ctx, id)
		if err != nil {
			return i, err
		}
		text := render.SearchText(a.HTML)
		s.writeMu.Lock()
		_, err = stmt.ExecContext(ctx, text, id)
		s.writeMu.Unlock()
		if err != nil {
			return i, err
		}
		if progress != nil {
			progress(i+1, len(ids))
		}
	}
	return len(ids), nil
}

func (s *Store) Backup(ctx context.Context, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	_ = os.Remove(dest)
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dest)
	return err
}

func (s *Store) Vacuum(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `VACUUM`)
	return err
}

func (s *Store) DeleteInactiveArticles(ctx context.Context) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM articles WHERE active=0`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) Optimize(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO articles_fts(articles_fts) VALUES('optimize')`)
	return err
}

func (s *Store) SetIngestState(ctx context.Context, editionID int64, title, status, errMsg string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO ingest_state(edition_id,title,status,error,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(edition_id,title) DO UPDATE SET status=excluded.status,error=excluded.error,updated_at=excluded.updated_at`,
		editionID, title, status, errMsg, time.Now().UTC().Format(time.RFC3339))
	return err
}

// Slugify turns a title into a stable, URL-safe identifier.
func Slugify(title string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r > 127:
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "article"
	}
	return out
}
