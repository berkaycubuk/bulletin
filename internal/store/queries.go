package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound is returned when a single-row lookup matches nothing.
var ErrNotFound = errors.New("not found")

// --- Feeds ---

// AddFeed inserts a feed, or returns the existing feed's id if the URL is
// already subscribed. The bool reports whether a new row was created.
func (s *Store) AddFeed(url, title, siteURL string) (int64, bool, error) {
	res, err := s.db.Exec(
		`INSERT INTO feeds (url, title, site_url) VALUES (?, ?, ?)
		 ON CONFLICT(url) DO NOTHING`, url, title, siteURL)
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		id, _ := res.LastInsertId()
		return id, true, nil
	}
	var id int64
	err = s.db.QueryRow(`SELECT id FROM feeds WHERE url = ?`, url).Scan(&id)
	return id, false, err
}

func scanFeed(row interface{ Scan(...any) error }) (Feed, error) {
	var f Feed
	err := row.Scan(&f.ID, &f.URL, &f.Title, &f.SiteURL, &f.AddedAt, &f.LastFetched,
		&f.FetchIntervalMin, &f.ETag, &f.LastModified, &f.Status, &f.Error)
	return f, err
}

const feedCols = `id, url, title, site_url, added_at, last_fetched,
	fetch_interval_min, etag, last_modified, status, error`

// ListFeeds returns all feeds with their unread item counts, ordered by title.
func (s *Store) ListFeeds() ([]Feed, error) {
	rows, err := s.db.Query(`SELECT ` + feedCols + ` FROM feeds ORDER BY title COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var feeds []Feed
	for rows.Next() {
		f, err := scanFeed(rows)
		if err != nil {
			return nil, err
		}
		feeds = append(feeds, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Attach unread counts.
	counts, err := s.unreadCounts()
	if err != nil {
		return nil, err
	}
	for i := range feeds {
		feeds[i].UnreadCount = counts[feeds[i].ID]
	}
	return feeds, nil
}

func (s *Store) unreadCounts() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT feed_id, COUNT(*) FROM items WHERE read = 0 GROUP BY feed_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		m[id] = n
	}
	return m, rows.Err()
}

// GetFeed looks a feed up by numeric id or by URL.
func (s *Store) GetFeed(idOrURL string) (Feed, error) {
	q := `SELECT ` + feedCols + ` FROM feeds WHERE `
	var arg any = idOrURL
	if id, err := strconv.ParseInt(idOrURL, 10, 64); err == nil {
		q += `id = ?`
		arg = id
	} else {
		q += `url = ?`
	}
	f, err := scanFeed(s.db.QueryRow(q, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Feed{}, ErrNotFound
	}
	return f, err
}

// RemoveFeed deletes a feed (and its items via cascade) by id or URL.
func (s *Store) RemoveFeed(idOrURL string) error {
	f, err := s.GetFeed(idOrURL)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM feeds WHERE id = ?`, f.ID)
	return err
}

// SubscribedURLs returns the set of feed and site URLs already subscribed.
func (s *Store) SubscribedURLs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT url, site_url FROM feeds`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var u, site string
		if err := rows.Scan(&u, &site); err != nil {
			return nil, err
		}
		set[u] = true
		if site != "" {
			set[site] = true
		}
	}
	return set, rows.Err()
}

// UpdateFeedFetchMeta records the result of a fetch attempt.
func (s *Store) UpdateFeedFetchMeta(id int64, etag, lastModified, status, errMsg string) error {
	_, err := s.db.Exec(
		`UPDATE feeds SET etag = ?, last_modified = ?, status = ?, error = ?, last_fetched = ? WHERE id = ?`,
		etag, lastModified, status, errMsg, time.Now().UTC(), id)
	return err
}

// SetFeedTitle updates the feed title/site only when currently empty.
func (s *Store) SetFeedMeta(id int64, title, siteURL string) error {
	_, err := s.db.Exec(
		`UPDATE feeds SET
		   title = CASE WHEN title = '' THEN ? ELSE title END,
		   site_url = CASE WHEN site_url = '' THEN ? ELSE site_url END
		 WHERE id = ?`, title, siteURL, id)
	return err
}

// --- Items ---

// UpsertItem inserts an item if its (feed_id, guid) is new. Returns true if inserted.
func (s *Store) UpsertItem(it Item) (bool, error) {
	res, err := s.db.Exec(
		`INSERT INTO items (feed_id, guid, link, title, author, content_html, summary, image_url, published_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(feed_id, guid) DO NOTHING`,
		it.FeedID, it.GUID, it.Link, it.Title, it.Author, it.ContentHTML, it.Summary, it.ImageURL, it.PublishedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// BackfillItemImage sets image_url on an existing item only when it is currently
// empty, letting a re-fetch fill in images for items stored before image support
// (UpsertItem leaves existing rows untouched). A no-op when imageURL is empty.
func (s *Store) BackfillItemImage(feedID int64, guid, imageURL string) error {
	if imageURL == "" {
		return nil
	}
	_, err := s.db.Exec(
		`UPDATE items SET image_url = ? WHERE feed_id = ? AND guid = ? AND image_url = ''`,
		imageURL, feedID, guid)
	return err
}

// ItemFilter controls listing of items.
type ItemFilter struct {
	FeedID     int64     // 0 = all feeds
	UnreadOnly bool
	StarredOnly bool
	Since      time.Time // zero = no lower bound
	Until      time.Time // zero = no upper bound
	Limit      int       // 0 = no limit
	Offset     int       // 0 = from the start
	VideoOnly  bool      // only items that look like videos (YouTube GUID/link)
	Random     bool      // shuffle order instead of newest-first
}

const itemCols = `i.id, i.feed_id, f.title, i.guid, i.link, i.title, i.author,
	i.content_html, i.summary, i.image_url, i.published_at, i.fetched_at, i.read, i.starred`

func scanItem(row interface{ Scan(...any) error }) (Item, error) {
	var it Item
	err := row.Scan(&it.ID, &it.FeedID, &it.FeedTitle, &it.GUID, &it.Link, &it.Title,
		&it.Author, &it.ContentHTML, &it.Summary, &it.ImageURL, &it.PublishedAt, &it.FetchedAt,
		&it.Read, &it.Starred)
	return it, err
}

// itemWhere builds the shared WHERE fragments and bind args for item queries.
// It covers every ItemFilter predicate except Limit/Offset/Random, which only
// affect result shape and are applied by the caller.
func itemWhere(f ItemFilter) (where []string, args []any) {
	if f.FeedID != 0 {
		where = append(where, "i.feed_id = ?")
		args = append(args, f.FeedID)
	}
	if f.UnreadOnly {
		where = append(where, "i.read = 0")
	}
	if f.StarredOnly {
		where = append(where, "i.starred = 1")
	}
	if !f.Since.IsZero() {
		where = append(where, "COALESCE(i.published_at, i.fetched_at) >= ?")
		args = append(args, f.Since.UTC())
	}
	if !f.Until.IsZero() {
		where = append(where, "COALESCE(i.published_at, i.fetched_at) < ?")
		args = append(args, f.Until.UTC())
	}
	if f.VideoOnly {
		// Approximate video detection at the SQL level; the caller still
		// validates each candidate with youtubeID before display.
		where = append(where, `(i.guid LIKE 'yt:video:%'
			OR i.link LIKE '%youtube.com/watch%'
			OR i.link LIKE '%youtube.com/shorts/%'
			OR i.link LIKE '%youtube.com/embed/%'
			OR i.link LIKE '%youtu.be/%')`)
	}
	return where, args
}

// ListItems returns items matching the filter, newest first by published/fetched time.
func (s *Store) ListItems(f ItemFilter) ([]Item, error) {
	where, args := itemWhere(f)
	q := `SELECT ` + itemCols + ` FROM items i JOIN feeds f ON f.id = i.feed_id`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Random {
		q += " ORDER BY RANDOM()"
	} else {
		q += " ORDER BY COALESCE(i.published_at, i.fetched_at) DESC, i.id DESC"
	}
	if f.Limit > 0 {
		q += " LIMIT " + strconv.Itoa(f.Limit)
	} else if f.Offset > 0 {
		q += " LIMIT -1" // SQLite requires a LIMIT before OFFSET
	}
	if f.Offset > 0 {
		q += " OFFSET " + strconv.Itoa(f.Offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// GetItem returns a single item by id.
func (s *Store) GetItem(id int64) (Item, error) {
	q := `SELECT ` + itemCols + ` FROM items i JOIN feeds f ON f.id = i.feed_id WHERE i.id = ?`
	it, err := scanItem(s.db.QueryRow(q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	return it, err
}

// AdjacentItems returns the items neighbouring cur within the same filtered,
// newest-first list that ListItems would produce: prev is the next-newer item
// and next is the next-older one. Either is nil at the ends of the list. The
// filter's Limit/Offset/Random fields are ignored.
func (s *Store) AdjacentItems(cur Item, f ItemFilter) (prev, next *Item, err error) {
	key := cur.FetchedAt
	if cur.PublishedAt.Valid {
		key = cur.PublishedAt.Time
	}
	base, baseArgs := itemWhere(f)

	// find walks one step away from cur using the same (time, id) sort key as
	// ListItems. cmp/order are ">"/"ASC" for the newer neighbour and "<"/"DESC"
	// for the older one; the tuple comparison breaks time ties on id.
	find := func(cmp, order string) (*Item, error) {
		where := append([]string{}, base...)
		where = append(where,
			"(COALESCE(i.published_at, i.fetched_at) "+cmp+" ?"+
				" OR (COALESCE(i.published_at, i.fetched_at) = ? AND i.id "+cmp+" ?))")
		args := append([]any{}, baseArgs...)
		args = append(args, key.UTC(), key.UTC(), cur.ID)
		q := `SELECT ` + itemCols + ` FROM items i JOIN feeds f ON f.id = i.feed_id WHERE ` +
			strings.Join(where, " AND ") +
			` ORDER BY COALESCE(i.published_at, i.fetched_at) ` + order + `, i.id ` + order + ` LIMIT 1`
		it, err := scanItem(s.db.QueryRow(q, args...))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &it, nil
	}

	if prev, err = find(">", "ASC"); err != nil {
		return nil, nil, err
	}
	if next, err = find("<", "DESC"); err != nil {
		return nil, nil, err
	}
	return prev, next, nil
}

// UndiscoveredItems returns items not yet processed by the discovery pass,
// each carrying its feed's URL and site URL, oldest first, capped at limit.
func (s *Store) UndiscoveredItems(limit int) ([]Item, error) {
	rows, err := s.db.Query(
		`SELECT i.id, i.feed_id, f.title, f.url, f.site_url, i.guid, i.link, i.title,
		        i.author, i.content_html, i.summary, i.published_at, i.fetched_at, i.read, i.starred
		 FROM items i JOIN feeds f ON f.id = i.feed_id
		 WHERE i.discovered = 0
		 ORDER BY i.id
		 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.FeedID, &it.FeedTitle, &it.FeedURL, &it.FeedSiteURL,
			&it.GUID, &it.Link, &it.Title, &it.Author, &it.ContentHTML, &it.Summary,
			&it.PublishedAt, &it.FetchedAt, &it.Read, &it.Starred); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// MarkItemsDiscovered flags items as already processed by discovery.
func (s *Store) MarkItemsDiscovered(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := s.db.Exec(`UPDATE items SET discovered = 1 WHERE id IN (`+placeholders+`)`, args...)
	return err
}

func (s *Store) SetRead(id int64, read bool) error {
	_, err := s.db.Exec(`UPDATE items SET read = ? WHERE id = ?`, boolToInt(read), id)
	return err
}

func (s *Store) SetStarred(id int64, starred bool) error {
	_, err := s.db.Exec(`UPDATE items SET starred = ? WHERE id = ?`, boolToInt(starred), id)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Discoveries ---

// UpsertDiscovery records a discovered candidate. If the site is already known
// and still pending, its score is incremented by delta and last_seen bumped.
func (s *Store) UpsertDiscovery(siteURL, feedURL, title string, delta int) error {
	_, err := s.db.Exec(
		`INSERT INTO discoveries (site_url, feed_url, title, score, last_seen)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(site_url) DO UPDATE SET
		   score = score + ?,
		   last_seen = excluded.last_seen,
		   feed_url = CASE WHEN discoveries.feed_url = '' THEN excluded.feed_url ELSE discoveries.feed_url END,
		   title = CASE WHEN discoveries.title = '' THEN excluded.title ELSE discoveries.title END`,
		siteURL, feedURL, title, delta, time.Now().UTC(), delta)
	return err
}

const discoveryCols = `id, feed_url, site_url, title, score, first_seen, last_seen, status`

func scanDiscovery(row interface{ Scan(...any) error }) (Discovery, error) {
	var d Discovery
	err := row.Scan(&d.ID, &d.FeedURL, &d.SiteURL, &d.Title, &d.Score,
		&d.FirstSeen, &d.LastSeen, &d.Status)
	return d, err
}

// ListDiscoveries returns discoveries with the given status, highest score first.
func (s *Store) ListDiscoveries(status string) ([]Discovery, error) {
	rows, err := s.db.Query(
		`SELECT `+discoveryCols+` FROM discoveries WHERE status = ? ORDER BY score DESC, last_seen DESC`,
		status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ds []Discovery
	for rows.Next() {
		d, err := scanDiscovery(rows)
		if err != nil {
			return nil, err
		}
		ds = append(ds, d)
	}
	return ds, rows.Err()
}

func (s *Store) GetDiscovery(id int64) (Discovery, error) {
	d, err := scanDiscovery(s.db.QueryRow(`SELECT `+discoveryCols+` FROM discoveries WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Discovery{}, ErrNotFound
	}
	return d, err
}

func (s *Store) SetDiscoveryStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE discoveries SET status = ? WHERE id = ?`, status, id)
	return err
}

// DiscoveryStatuses maps each recorded discovery's site URL to its status,
// so a discovery pass can skip already-decided candidates.
func (s *Store) DiscoveryStatuses() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT site_url, status FROM discoveries`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var site, status string
		if err := rows.Scan(&site, &status); err != nil {
			return nil, err
		}
		m[site] = status
	}
	return m, rows.Err()
}

// DiscoveredSites returns the set of site URLs already recorded as discoveries,
// regardless of status, so the discovery pass can avoid re-surfacing dismissed ones.
func (s *Store) DiscoveredSites() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT site_url FROM discoveries`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		set[u] = true
	}
	return set, rows.Err()
}

// --- Probe cache ---

// ProbeFresh reports whether domain was probed within ttl, and the feed URL found
// (empty if none was found).
func (s *Store) ProbeFresh(domain string, ttl time.Duration) (found string, fresh bool, err error) {
	var last time.Time
	err = s.db.QueryRow(`SELECT last_probed, found_feed_url FROM probe_cache WHERE domain = ?`, domain).
		Scan(&last, &found)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return found, time.Since(last) < ttl, nil
}

// RecordProbe stores the outcome of probing a domain.
func (s *Store) RecordProbe(domain, foundFeedURL string) error {
	_, err := s.db.Exec(
		`INSERT INTO probe_cache (domain, last_probed, found_feed_url) VALUES (?, ?, ?)
		 ON CONFLICT(domain) DO UPDATE SET last_probed = excluded.last_probed, found_feed_url = excluded.found_feed_url`,
		domain, time.Now().UTC(), foundFeedURL)
	return err
}
