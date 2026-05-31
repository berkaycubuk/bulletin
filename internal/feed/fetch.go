// Package feed fetches and parses RSS/Atom/JSON feeds into storable items.
package feed

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/berkaycubuk/bulletin/internal/store"
	"github.com/mmcdole/gofeed"
)

// UserAgent identifies the client to feed servers.
const UserAgent = "bulletin/0.1 (+https://github.com/berkaycubuk/bulletin)"

// maxBody caps how much of a response body we read (16 MB); some full-content
// feeds (e.g. archives carrying every post) run to several megabytes.
const maxBody = 16 << 20

var httpClient = &http.Client{Timeout: 20 * time.Second}

// Result is the outcome of fetching a single feed.
type Result struct {
	NotModified  bool
	Title        string
	SiteURL      string
	ETag         string
	LastModified string
	Items        []store.Item
}

// Fetch retrieves a feed, sending conditional-GET headers. When the server
// reports 304 Not Modified, Result.NotModified is true and Items is empty.
func Fetch(ctx context.Context, feedURL, etag, lastModified string) (*Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, application/json;q=0.9, */*;q=0.8")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return &Result{NotModified: true, ETag: etag, LastModified: lastModified}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	parsed, err := gofeed.NewParser().ParseString(string(body))
	if err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}

	res := &Result{
		Title:        strings.TrimSpace(parsed.Title),
		SiteURL:      parsed.Link,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}
	for _, gi := range parsed.Items {
		res.Items = append(res.Items, toItem(gi))
	}
	return res, nil
}

// toItem converts a gofeed item into a storable item.
func toItem(gi *gofeed.Item) store.Item {
	guid := strings.TrimSpace(gi.GUID)
	if guid == "" {
		guid = strings.TrimSpace(gi.Link)
	}
	if guid == "" {
		guid = strings.TrimSpace(gi.Title)
	}

	content := gi.Content
	if strings.TrimSpace(content) == "" {
		content = gi.Description
	}

	var author string
	if gi.Author != nil {
		author = gi.Author.Name
	}

	var published sql.NullTime
	if gi.PublishedParsed != nil {
		published = sql.NullTime{Time: gi.PublishedParsed.UTC(), Valid: true}
	} else if gi.UpdatedParsed != nil {
		published = sql.NullTime{Time: gi.UpdatedParsed.UTC(), Valid: true}
	}

	return store.Item{
		GUID:        guid,
		Link:        gi.Link,
		Title:       strings.TrimSpace(gi.Title),
		Author:      author,
		ContentHTML: content,
		Summary:     strings.TrimSpace(gi.Description),
		PublishedAt: published,
	}
}
