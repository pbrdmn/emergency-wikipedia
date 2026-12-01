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
	// The bookmark tree migration replaces the old flat bookmarks and
	// collections tables. Keep a consistent copy of the database first.
	if version < 7 && s.dbPath != ":memory:" && (s.hasTable("bookmarks") || s.hasTable("collections")) {
		if _, err := s.backup(version); err != nil {
			return fmt.Errorf("backup before bookmark migration: %w", err)
		}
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
	if s.hasTable("bookmarks") && !s.hasColumn("bookmarks", "folder") {
		_, _ = s.db.Exec(`ALTER TABLE bookmarks ADD COLUMN folder TEXT NOT NULL DEFAULT ''`)
	}
	if version < 7 {
		if err := s.migrateBookmarkTree(); err != nil {
			return fmt.Errorf("migrate bookmark tree: %w", err)
		}
	}
	_, _ = s.db.Exec(`PRAGMA user_version = 7`)
	return nil
}

func (s *Store) hasTable(table string) bool {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n)
	return err == nil && n > 0
}

// backup writes a consistent copy of the database using VACUUM INTO.
func (s *Store) backup(version int) (string, error) {
	if s.dbPath == "" || s.dbPath == ":memory:" {
		return "", nil
	}
	stamp := time.Now().UTC().Format("20060102-150405.000000000")
	path := fmt.Sprintf("%s.bak-v%d-%s", s.dbPath, version, stamp)
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return "", err
	}
	return path, nil
}

// migrateBookmarkTree folds the legacy flat bookmarks and named collections
// into bookmark_folders and bookmark_entries, then drops the old tables.
func (s *Store) migrateBookmarkTree() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339)
	folderIDs := map[string]int64{}
	positions := map[int64]int{}

	ensureRoot := func(name, createdAt string) (int64, error) {
		if name == "" {
			return 0, nil
		}
		key := strings.ToLower(name)
		if id, ok := folderIDs[key]; ok {
			return id, nil
		}
		var id int64
		err := tx.QueryRow(`SELECT id FROM bookmark_folders WHERE parent_id=0 AND name=? COLLATE NOCASE`, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			if createdAt == "" {
				createdAt = now
			}
			res, err := tx.Exec(`INSERT INTO bookmark_folders(parent_id,name,position,created_at) VALUES(0,?,?,?)`,
				name, positions[0], createdAt)
			if err != nil {
				return 0, err
			}
			id, err = res.LastInsertId()
			if err != nil {
				return 0, err
			}
			positions[0]++
		} else if err != nil {
			return 0, err
		}
		folderIDs[key] = id
		return id, nil
	}

	insertEntry := func(articleID, folderID int64, note, createdAt string) error {
		if createdAt == "" {
			createdAt = now
		}
		pos := positions[folderID]
		res, err := tx.Exec(`INSERT OR IGNORE INTO bookmark_entries(article_id,folder_id,note,position,created_at) VALUES(?,?,?,?,?)`,
			articleID, folderID, note, pos, createdAt)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			positions[folderID] = pos + 1
		}
		return nil
	}

	collectionFolders := map[int64]int64{}
	if s.hasTable("collections") {
		rows, err := tx.Query(`SELECT id,name,created_at FROM collections ORDER BY id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var name, createdAt string
			if err := rows.Scan(&id, &name, &createdAt); err != nil {
				rows.Close()
				return err
			}
			fid, err := ensureRoot(name, createdAt)
			if err != nil {
				rows.Close()
				return err
			}
			collectionFolders[id] = fid
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	if s.hasTable("collection_items") {
		rows, err := tx.Query(`SELECT collection_id,article_id,added_at FROM collection_items ORDER BY collection_id,added_at,article_id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var collectionID, articleID int64
			var addedAt string
			if err := rows.Scan(&collectionID, &articleID, &addedAt); err != nil {
				rows.Close()
				return err
			}
			fid := collectionFolders[collectionID]
			if err := insertEntry(articleID, fid, "", addedAt); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	if s.hasTable("bookmarks") {
		rows, err := tx.Query(`SELECT article_id,note,folder,created_at FROM bookmarks ORDER BY created_at,article_id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var articleID int64
			var note, folder, createdAt string
			if err := rows.Scan(&articleID, &note, &folder, &createdAt); err != nil {
				rows.Close()
				return err
			}
			fid := int64(0)
			if strings.TrimSpace(folder) != "" {
				fid, err = ensureRoot(strings.TrimSpace(folder), createdAt)
				if err != nil {
					rows.Close()
					return err
				}
			}
			if err := insertEntry(articleID, fid, note, createdAt); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	for _, table := range []string{"collection_items", "collections", "bookmarks"} {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			return err
		}
	}
	return tx.Commit()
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
	Folder     string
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
	folderIDs, err := s.FolderIDsForPath(ctx, f.Folder)
	if err != nil {
		return nil, err
	}
	if titleQuery != "" {
		like := "%" + titleQuery + "%"
		clauses := []string{"a.edition_id=?", "a.active=1", "a.title LIKE ? COLLATE NOCASE"}
		args := []any{editionID, like}
		if f.Bookmarked {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM bookmark_entries be WHERE be.article_id=a.id)")
		}
		if f.RecentDays > 0 {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM history h WHERE h.article_id=a.id AND h.last_viewed_at>=?)")
			args = append(args, time.Now().AddDate(0, 0, -f.RecentDays).UTC().Format(time.RFC3339))
		}
		if f.Folder != "" {
			if len(folderIDs) == 0 {
				clauses = append(clauses, "0")
			} else {
				clauses = append(clauses, "EXISTS(SELECT 1 FROM bookmark_entries be WHERE be.article_id=a.id AND be.folder_id IN ("+placeholders(len(folderIDs))+"))")
				for _, id := range folderIDs {
					args = append(args, id)
				}
			}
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
		joins += " JOIN bookmark_entries bm ON bm.article_id=a.id"
	}
	if f.RecentDays > 0 {
		joins += " JOIN history h ON h.article_id=a.id"
		clauses = append(clauses, "h.last_viewed_at>=?")
		args = append(args, time.Now().AddDate(0, 0, -f.RecentDays).UTC().Format(time.RFC3339))
	}
	if f.Folder != "" {
		if len(folderIDs) == 0 {
			clauses = append(clauses, "0")
		} else {
			clauses = append(clauses, "EXISTS(SELECT 1 FROM bookmark_entries be WHERE be.article_id=a.id AND be.folder_id IN ("+placeholders(len(folderIDs))+"))")
			for _, id := range folderIDs {
				args = append(args, id)
			}
		}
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
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_entries WHERE article_id=?`, articleID).Scan(&exists)
	if err != nil {
		return false, err
	}
	if exists > 0 {
		_, err = s.db.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE article_id=?`, articleID)
		return false, err
	}
	pos := nextPosition(ctx, s.db, "bookmark_entries", 0)
	_, err = s.db.ExecContext(ctx, `INSERT INTO bookmark_entries(article_id,folder_id,note,position,created_at) VALUES(?,0,'',?,?)`,
		articleID, pos, time.Now().UTC().Format(time.RFC3339))
	return true, err
}

func (s *Store) IsBookmarked(ctx context.Context, articleID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_entries WHERE article_id=?`, articleID).Scan(&n)
	return n > 0, err
}

// Bookmark is an article placement in the bookmark tree.
type Bookmark struct {
	model.SearchResult
	EntryID   int64
	FolderID  int64
	Folder    string
	Note      string
	Position  int
	CreatedAt string
}

// SetBookmark keeps the legacy single-placement semantics: the article is
// moved to the given folder path (or the root) and any other placements are
// removed.
func (s *Store) SetBookmark(ctx context.Context, articleID int64, folder, note string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	folderID, err := s.ensureFolderPathLocked(ctx, folder)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE article_id=?`, articleID); err != nil {
		return err
	}
	pos := nextPosition(ctx, s.db, "bookmark_entries", folderID)
	_, err = s.db.ExecContext(ctx, `INSERT INTO bookmark_entries(article_id,folder_id,note,position,created_at) VALUES(?,?,?,?,?)`,
		articleID, folderID, note, pos, time.Now().UTC().Format(time.RFC3339))
	return err
}

// AddBookmarkEntry adds an article placement to a folder, keeping any other
// placements. Adding the same article to the same folder updates its note.
func (s *Store) AddBookmarkEntry(ctx context.Context, articleID, folderID int64, note string) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if folderID != 0 {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_folders WHERE id=?`, folderID).Scan(&n); err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, fmt.Errorf("folder %d does not exist", folderID)
		}
	}
	pos := nextPosition(ctx, s.db, "bookmark_entries", folderID)
	_, err := s.db.ExecContext(ctx, `INSERT INTO bookmark_entries(article_id,folder_id,note,position,created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(article_id,folder_id) DO UPDATE SET note=excluded.note`,
		articleID, folderID, note, pos, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `SELECT id FROM bookmark_entries WHERE article_id=? AND folder_id=?`, articleID, folderID).Scan(&id)
	return id, err
}

func (s *Store) RemoveBookmark(ctx context.Context, articleID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE article_id=?`, articleID)
	return err
}

func (s *Store) RemoveBookmarkEntry(ctx context.Context, entryID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE id=?`, entryID)
	return err
}

// MoveBookmarkEntry moves a placement to another folder. If the article is
// already present in the target folder, the source placement is removed.
func (s *Store) MoveBookmarkEntry(ctx context.Context, entryID, folderID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var articleID, oldFolder int64
	if err := s.db.QueryRowContext(ctx, `SELECT article_id,folder_id FROM bookmark_entries WHERE id=?`, entryID).Scan(&articleID, &oldFolder); err != nil {
		return err
	}
	if oldFolder == folderID {
		return nil
	}
	if folderID != 0 {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_folders WHERE id=?`, folderID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("folder %d does not exist", folderID)
		}
	}
	var existing int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM bookmark_entries WHERE article_id=? AND folder_id=?`, articleID, folderID).Scan(&existing)
	if err == nil && existing != 0 {
		_, err = s.db.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE id=?`, entryID)
		return err
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pos := nextPosition(ctx, s.db, "bookmark_entries", folderID)
	_, err = s.db.ExecContext(ctx, `UPDATE bookmark_entries SET folder_id=?, position=? WHERE id=?`, folderID, pos, entryID)
	return err
}

func (s *Store) MoveBookmarkEntryUp(ctx context.Context, entryID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.moveEntryLocked(ctx, entryID, -1)
}

func (s *Store) MoveBookmarkEntryDown(ctx context.Context, entryID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.moveEntryLocked(ctx, entryID, 1)
}

func (s *Store) moveEntryLocked(ctx context.Context, entryID int64, delta int) error {
	var folderID int64
	var pos int
	if err := s.db.QueryRowContext(ctx, `SELECT folder_id,position FROM bookmark_entries WHERE id=?`, entryID).Scan(&folderID, &pos); err != nil {
		return err
	}
	op, order := "<", "DESC"
	if delta > 0 {
		op, order = ">", "ASC"
	}
	var otherID int64
	var otherPos int
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT id,position FROM bookmark_entries WHERE folder_id=? AND position %s ? ORDER BY position %s LIMIT 1`, op, order), folderID, pos).Scan(&otherID, &otherPos)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE bookmark_entries SET position=? WHERE id=?`, otherPos, entryID); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE bookmark_entries SET position=? WHERE id=?`, pos, otherID)
	return err
}

func (s *Store) Bookmarks(ctx context.Context) ([]Bookmark, error) {
	folders, err := s.BookmarkFolders(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]model.BookmarkFolder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT be.id,be.article_id,be.folder_id,be.note,be.position,be.created_at,
		       a.title,a.slug,a.word_count
		FROM bookmark_entries be JOIN articles a ON a.id=be.article_id
		ORDER BY be.folder_id,be.position,be.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bookmark
	for rows.Next() {
		var b Bookmark
		if err := rows.Scan(&b.EntryID, &b.ID, &b.FolderID, &b.Note, &b.Position, &b.CreatedAt,
			&b.Title, &b.Slug, &b.WordCount); err != nil {
			return nil, err
		}
		b.Folder = folderPathFromMap(byID, b.FolderID)
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Folder != out[j].Folder {
			return out[i].Folder < out[j].Folder
		}
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

func (s *Store) BookmarkFolders(ctx context.Context) ([]model.BookmarkFolder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,parent_id,name,position,created_at FROM bookmark_folders ORDER BY parent_id,position,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.BookmarkFolder
	for rows.Next() {
		var f model.BookmarkFolder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.Name, &f.Position, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) FolderPath(ctx context.Context, folderID int64) (string, error) {
	if folderID == 0 {
		return "", nil
	}
	folders, err := s.BookmarkFolders(ctx)
	if err != nil {
		return "", err
	}
	byID := make(map[int64]model.BookmarkFolder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	return folderPathFromMap(byID, folderID), nil
}

// EnsureFolderPath creates any missing folders in a slash-separated path.
func (s *Store) EnsureFolderPath(ctx context.Context, path string) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.ensureFolderPathLocked(ctx, path)
}

func (s *Store) ensureFolderPathLocked(ctx context.Context, path string) (int64, error) {
	parent := int64(0)
	for _, name := range splitFolderPath(path) {
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM bookmark_folders WHERE parent_id=? AND name=? COLLATE NOCASE`, parent, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			pos := nextPosition(ctx, s.db, "bookmark_folders", parent)
			res, err := s.db.ExecContext(ctx, `INSERT INTO bookmark_folders(parent_id,name,position,created_at) VALUES(?,?,?,?)`,
				parent, name, pos, time.Now().UTC().Format(time.RFC3339))
			if err != nil {
				return 0, err
			}
			id, err = res.LastInsertId()
			if err != nil {
				return 0, err
			}
		} else if err != nil {
			return 0, err
		}
		parent = id
	}
	return parent, nil
}

func (s *Store) CreateFolder(ctx context.Context, parentID int64, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("folder name is required")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if parentID != 0 {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_folders WHERE id=?`, parentID).Scan(&n); err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, fmt.Errorf("parent folder %d does not exist", parentID)
		}
	}
	pos := nextPosition(ctx, s.db, "bookmark_folders", parentID)
	res, err := s.db.ExecContext(ctx, `INSERT INTO bookmark_folders(parent_id,name,position,created_at) VALUES(?,?,?,?)`,
		parentID, name, pos, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) RenameFolder(ctx context.Context, folderID int64, name string) error {
	name = strings.TrimSpace(name)
	if folderID == 0 || name == "" {
		return fmt.Errorf("invalid folder rename")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE bookmark_folders SET name=? WHERE id=?`, name, folderID)
	return err
}

// MoveFolder reparents a folder. Moving a folder inside itself or one of its
// descendants is rejected.
func (s *Store) MoveFolder(ctx context.Context, folderID, newParentID int64) error {
	if folderID == 0 {
		return fmt.Errorf("cannot move the bookmark root")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	folders, err := s.folderMapLocked(ctx)
	if err != nil {
		return err
	}
	if _, ok := folders[folderID]; !ok {
		return fmt.Errorf("folder %d does not exist", folderID)
	}
	if newParentID != 0 {
		if _, ok := folders[newParentID]; !ok {
			return fmt.Errorf("parent folder %d does not exist", newParentID)
		}
	}
	for id := newParentID; id != 0; id = folders[id].ParentID {
		if id == folderID {
			return fmt.Errorf("cannot move a folder inside itself")
		}
	}
	pos := nextPosition(ctx, s.db, "bookmark_folders", newParentID)
	_, err = s.db.ExecContext(ctx, `UPDATE bookmark_folders SET parent_id=?,position=? WHERE id=?`, newParentID, pos, folderID)
	return err
}

func (s *Store) MoveFolderUp(ctx context.Context, folderID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.moveFolderLocked(ctx, folderID, -1)
}

func (s *Store) MoveFolderDown(ctx context.Context, folderID int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.moveFolderLocked(ctx, folderID, 1)
}

func (s *Store) moveFolderLocked(ctx context.Context, folderID int64, delta int) error {
	if folderID == 0 {
		return nil
	}
	var parentID int64
	var pos int
	if err := s.db.QueryRowContext(ctx, `SELECT parent_id,position FROM bookmark_folders WHERE id=?`, folderID).Scan(&parentID, &pos); err != nil {
		return err
	}
	op, order := "<", "DESC"
	if delta > 0 {
		op, order = ">", "ASC"
	}
	var otherID int64
	var otherPos int
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT id,position FROM bookmark_folders WHERE parent_id=? AND position %s ? ORDER BY position %s LIMIT 1`, op, order), parentID, pos).Scan(&otherID, &otherPos)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE bookmark_folders SET position=? WHERE id=?`, otherPos, folderID); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE bookmark_folders SET position=? WHERE id=?`, pos, otherID)
	return err
}

// DeleteFolder removes a folder and all of its descendants and bookmark
// placements. When recursive is false a non-empty folder is left untouched.
func (s *Store) DeleteFolder(ctx context.Context, folderID int64, recursive bool) error {
	if folderID == 0 {
		return fmt.Errorf("cannot delete the bookmark root")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	folders, err := s.folderMapLocked(ctx)
	if err != nil {
		return err
	}
	if _, ok := folders[folderID]; !ok {
		return fmt.Errorf("folder %d does not exist", folderID)
	}
	ids := descendantIDs(folders, folderID)
	if !recursive {
		var n int
		for _, id := range ids {
			if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_entries WHERE folder_id=?`, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("folder is not empty")
			}
		}
		if len(ids) > 1 {
			return fmt.Errorf("folder has subfolders")
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_entries WHERE folder_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM bookmark_folders WHERE id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FolderEntries returns bookmark placements in a folder, optionally including
// all descendant folders.
func (s *Store) FolderEntries(ctx context.Context, folderID int64, recursive bool) ([]Bookmark, error) {
	ids := []int64{folderID}
	if recursive && folderID != 0 {
		folders, err := s.folderMapLocked(ctx)
		if err != nil {
			return nil, err
		}
		ids = descendantIDs(folders, folderID)
	}
	all, err := s.Bookmarks(ctx)
	if err != nil {
		return nil, err
	}
	allowed := make(map[int64]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	var out []Bookmark
	for _, b := range all {
		if allowed[b.FolderID] {
			out = append(out, b)
		}
	}
	return out, nil
}

// FolderIDsForPath resolves a slash-separated folder path to the folder and
// all of its descendants.
func (s *Store) FolderIDsForPath(ctx context.Context, path string) ([]int64, error) {
	path = strings.Trim(path, "/ ")
	if path == "" {
		return nil, nil
	}
	parent := int64(0)
	for _, name := range splitFolderPath(path) {
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM bookmark_folders WHERE parent_id=? AND name=? COLLATE NOCASE`, parent, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		parent = id
	}
	folders, err := s.folderMapLocked(ctx)
	if err != nil {
		return nil, err
	}
	return descendantIDs(folders, parent), nil
}

func (s *Store) folderMapLocked(ctx context.Context) (map[int64]model.BookmarkFolder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,parent_id,name,position,created_at FROM bookmark_folders`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.BookmarkFolder)
	for rows.Next() {
		var f model.BookmarkFolder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.Name, &f.Position, &f.CreatedAt); err != nil {
			return nil, err
		}
		out[f.ID] = f
	}
	return out, rows.Err()
}

func splitFolderPath(path string) []string {
	var out []string
	for _, part := range strings.Split(path, "/") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func folderPathFromMap(folders map[int64]model.BookmarkFolder, id int64) string {
	var names []string
	seen := map[int64]bool{}
	for id != 0 {
		if seen[id] {
			break
		}
		seen[id] = true
		f, ok := folders[id]
		if !ok {
			break
		}
		names = append(names, f.Name)
		id = f.ParentID
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return strings.Join(names, "/")
}

func descendantIDs(folders map[int64]model.BookmarkFolder, root int64) []int64 {
	out := []int64{root}
	for i := 0; i < len(out); i++ {
		for id, f := range folders {
			if f.ParentID == out[i] {
				out = append(out, id)
			}
		}
	}
	return out
}

func nextPosition(ctx context.Context, db *sql.DB, table string, parent int64) int {
	column := "folder_id"
	if table == "bookmark_folders" {
		column = "parent_id"
	}
	var pos int
	_ = db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COALESCE(MAX(position),-1)+1 FROM %s WHERE %s=?`, table, column), parent).Scan(&pos)
	return pos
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
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmark_entries`).Scan(&st.Bookmarks)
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

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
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
