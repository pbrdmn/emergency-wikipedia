PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS editions (
    id            INTEGER PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    language      TEXT NOT NULL DEFAULT 'en',
    source        TEXT NOT NULL,
    source_ref    TEXT NOT NULL DEFAULT '',
    snapshot_at   TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'building',
    article_count INTEGER NOT NULL DEFAULT 0,
    params        TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS articles (
    id          INTEGER PRIMARY KEY,
    edition_id  INTEGER NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
    pageid      INTEGER NOT NULL DEFAULT 0,
    title       TEXT NOT NULL,
    slug        TEXT NOT NULL,
    revision_id INTEGER NOT NULL DEFAULT 0,
    revision_at TEXT NOT NULL DEFAULT '',
    source_url  TEXT NOT NULL DEFAULT '',
    html        BLOB NOT NULL,
    text        TEXT NOT NULL,
    summary     TEXT NOT NULL DEFAULT '',
    word_count  INTEGER NOT NULL DEFAULT 0,
    rank        INTEGER NOT NULL DEFAULT 0,
    views       INTEGER NOT NULL DEFAULT 0,
    fetched_at  TEXT NOT NULL,
    active      INTEGER NOT NULL DEFAULT 1,
    image       BLOB,
    image_mime  TEXT NOT NULL DEFAULT '',
    image_alt   TEXT NOT NULL DEFAULT '',
    image_source TEXT NOT NULL DEFAULT '',
    image_author TEXT NOT NULL DEFAULT '',
    image_license TEXT NOT NULL DEFAULT '',
    image_license_url TEXT NOT NULL DEFAULT '',
    UNIQUE(edition_id, title),
    UNIQUE(edition_id, slug)
);

CREATE INDEX IF NOT EXISTS articles_pageid_idx ON articles(edition_id, pageid);
CREATE INDEX IF NOT EXISTS articles_title_idx ON articles(edition_id, title COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS articles_popular_idx ON articles(edition_id, active, rank);

CREATE TABLE IF NOT EXISTS links (
    source_id    INTEGER NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    target_title TEXT NOT NULL,
    target_id    INTEGER REFERENCES articles(id) ON DELETE SET NULL,
    anchor       TEXT NOT NULL DEFAULT '',
    ordinal      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, target_title, anchor)
);

CREATE INDEX IF NOT EXISTS links_target_idx ON links(target_id);
CREATE INDEX IF NOT EXISTS links_title_idx ON links(target_title COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS bookmark_folders (
    id         INTEGER PRIMARY KEY,
    parent_id  INTEGER NOT NULL DEFAULT 0,
    name       TEXT NOT NULL,
    position   INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS bookmark_folders_parent_idx ON bookmark_folders(parent_id, position);
CREATE TABLE IF NOT EXISTS bookmark_entries (
    id         INTEGER PRIMARY KEY,
    article_id INTEGER NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    folder_id  INTEGER NOT NULL DEFAULT 0,
    note       TEXT NOT NULL DEFAULT '',
    position   INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE(article_id, folder_id)
);
CREATE INDEX IF NOT EXISTS bookmark_entries_folder_idx ON bookmark_entries(folder_id, position);

CREATE TABLE IF NOT EXISTS history (
    article_id     INTEGER PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE,
    last_viewed_at TEXT NOT NULL,
    view_count     INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS remote_searches (
    term         TEXT PRIMARY KEY,
    results_json TEXT NOT NULL,
    fetched_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ingest_state (
    edition_id INTEGER NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    status     TEXT NOT NULL DEFAULT 'pending',
    error      TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (edition_id, title)
);

CREATE VIRTUAL TABLE IF NOT EXISTS articles_fts USING fts5(
    title,
    text,
    summary,
    content='articles',
    content_rowid='id',
    tokenize='porter unicode61 remove_diacritics 2'
);

CREATE TRIGGER IF NOT EXISTS articles_ai AFTER INSERT ON articles BEGIN
    INSERT INTO articles_fts(rowid, title, text, summary)
    VALUES (new.id, new.title, new.text, new.summary);
END;

CREATE TRIGGER IF NOT EXISTS articles_ad AFTER DELETE ON articles BEGIN
    INSERT INTO articles_fts(articles_fts, rowid, title, text, summary)
    VALUES ('delete', old.id, old.title, old.text, old.summary);
END;

CREATE TRIGGER IF NOT EXISTS articles_au AFTER UPDATE OF title, text, summary ON articles BEGIN
    INSERT INTO articles_fts(articles_fts, rowid, title, text, summary)
    VALUES ('delete', old.id, old.title, old.text, old.summary);
    INSERT INTO articles_fts(rowid, title, text, summary)
    VALUES (new.id, new.title, new.text, new.summary);
END;

CREATE TABLE IF NOT EXISTS jobs (
    id            INTEGER PRIMARY KEY,
    edition_id    INTEGER NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    source_id     INTEGER NOT NULL DEFAULT 0,
    status        TEXT NOT NULL DEFAULT 'queued',
    total         INTEGER NOT NULL DEFAULT 0,
    done          INTEGER NOT NULL DEFAULT 0,
    failed        INTEGER NOT NULL DEFAULT 0,
    error         TEXT NOT NULL DEFAULT '',
    payload       TEXT NOT NULL DEFAULT '[]',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS jobs_source_idx ON jobs(source_id, kind, status);

CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS search_history (
    term      TEXT PRIMARY KEY,
    last_used TEXT NOT NULL,
    uses      INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS saved_searches (
    term       TEXT PRIMARY KEY,
    created_at TEXT NOT NULL
);
