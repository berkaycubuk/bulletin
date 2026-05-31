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
	"golang.org/x/net/html"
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
		ImageURL:    firstImage(gi, content),
		PublishedAt: published,
	}
}

// firstImage picks a representative image URL for an item, preferring the
// feed's structured fields and falling back to the first <img> in the content.
func firstImage(gi *gofeed.Item, content string) string {
	if gi.Image != nil {
		if u := strings.TrimSpace(gi.Image.URL); u != "" {
			return u
		}
	}
	// media:thumbnail / media:content (Media RSS), used by many news feeds.
	for _, key := range []string{"thumbnail", "content"} {
		for _, ext := range gi.Extensions["media"][key] {
			if u := strings.TrimSpace(ext.Attrs["url"]); u != "" {
				return u
			}
		}
	}
	// YouTube nests the thumbnail one level down, inside <media:group>.
	for _, grp := range gi.Extensions["media"]["group"] {
		for _, key := range []string{"thumbnail", "content"} {
			for _, ext := range grp.Children[key] {
				if u := strings.TrimSpace(ext.Attrs["url"]); u != "" {
					return u
				}
			}
		}
	}
	// Image enclosures (podcasts/news often attach a cover image).
	for _, enc := range gi.Enclosures {
		if strings.HasPrefix(enc.Type, "image/") {
			if u := strings.TrimSpace(enc.URL); u != "" {
				return u
			}
		}
	}
	return firstIMGSrc(content)
}

// firstIMGSrc returns the src of the first <img> in an HTML fragment, or "".
func firstIMGSrc(htmlStr string) string {
	if strings.TrimSpace(htmlStr) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return ""
	}
	var src string
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "img" {
			for _, a := range n.Attr {
				if a.Key == "src" && strings.TrimSpace(a.Val) != "" {
					src = strings.TrimSpace(a.Val)
					return true
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(doc)
	return src
}
