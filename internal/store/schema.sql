CREATE TABLE IF NOT EXISTS feeds (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    url                TEXT NOT NULL UNIQUE,
    title              TEXT NOT NULL DEFAULT '',
    site_url           TEXT NOT NULL DEFAULT '',
    added_at           TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_fetched       TIMESTAMP,
    fetch_interval_min INTEGER NOT NULL DEFAULT 60,
    etag               TEXT NOT NULL DEFAULT '',
    last_modified      TEXT NOT NULL DEFAULT '',
    status             TEXT NOT NULL DEFAULT 'ok',
    error              TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS items (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    feed_id      INTEGER NOT NULL REFERENCES feeds(id) ON DELETE CASCADE,
    guid         TEXT NOT NULL,
    link         TEXT NOT NULL DEFAULT '',
    title        TEXT NOT NULL DEFAULT '',
    author       TEXT NOT NULL DEFAULT '',
    content_html TEXT NOT NULL DEFAULT '',
    summary      TEXT NOT NULL DEFAULT '',
    image_url    TEXT NOT NULL DEFAULT '',
    published_at TIMESTAMP,
    fetched_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    read         INTEGER NOT NULL DEFAULT 0,
    starred      INTEGER NOT NULL DEFAULT 0,
    discovered   INTEGER NOT NULL DEFAULT 0,
    UNIQUE(feed_id, guid)
);

CREATE INDEX IF NOT EXISTS idx_items_feed       ON items(feed_id);
CREATE INDEX IF NOT EXISTS idx_items_published  ON items(published_at);
CREATE INDEX IF NOT EXISTS idx_items_fetched    ON items(fetched_at);
CREATE INDEX IF NOT EXISTS idx_items_discovered ON items(discovered);

CREATE TABLE IF NOT EXISTS discoveries (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    feed_url   TEXT NOT NULL DEFAULT '',
    site_url   TEXT NOT NULL UNIQUE,
    title      TEXT NOT NULL DEFAULT '',
    score      INTEGER NOT NULL DEFAULT 1,
    first_seen TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_seen  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    status     TEXT NOT NULL DEFAULT 'pending'
);

CREATE TABLE IF NOT EXISTS probe_cache (
    domain         TEXT PRIMARY KEY,
    last_probed    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    found_feed_url TEXT NOT NULL DEFAULT ''
);
