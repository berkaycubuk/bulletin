// Package runner orchestrates a refresh: fetch every feed, store new items,
// then run a discovery pass over what was just fetched.
package runner

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/berkaycubuk/bulletin/internal/discover"
	"github.com/berkaycubuk/bulletin/internal/feed"
	"github.com/berkaycubuk/bulletin/internal/store"
)

// Subscribe detects the feed for input (a feed URL or a site to auto-detect),
// subscribes to it, and fetches its initial items. Returns the feed id, its
// resolved title, and whether a new subscription was created.
func Subscribe(ctx context.Context, st *store.Store, input string) (id int64, title string, created bool, err error) {
	feedURL, detectedTitle := discover.ProbeForFeed(ctx, input)
	if feedURL == "" {
		return 0, "", false, fmt.Errorf("no feed found at %s", input)
	}
	title = detectedTitle

	res, err := feed.Fetch(ctx, feedURL, "", "")
	if err != nil {
		return 0, "", false, fmt.Errorf("fetch %s: %w", feedURL, err)
	}
	if res.Title != "" {
		title = res.Title
	}
	if strings.TrimSpace(title) == "" {
		title = hostLabel(res.SiteURL, feedURL)
	}

	id, created, err = st.AddFeed(feedURL, title, res.SiteURL)
	if err != nil {
		return 0, "", false, err
	}
	_ = st.SetFeedMeta(id, title, res.SiteURL)
	_ = st.UpdateFeedFetchMeta(id, res.ETag, res.LastModified, "ok", "")
	for _, it := range res.Items {
		it.FeedID = id
		_, _ = st.UpsertItem(it)
	}
	return id, title, created, nil
}

// hostLabel derives a human label from the first parseable URL's host,
// stripping a leading "www." (e.g. "https://www.example.com/atom.xml" -> "example.com").
func hostLabel(urls ...string) string {
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			return strings.TrimPrefix(u.Hostname(), "www.")
		}
	}
	return "(untitled)"
}

// Summary reports the outcome of a refresh.
type Summary struct {
	FeedsChecked int
	FeedsErrored int
	NewItems     int
	Discovery    discover.Summary
}

// Options tunes a refresh.
type Options struct {
	Discover bool // run the discovery pass after fetching
}

// Refresh fetches all subscribed feeds and (optionally) runs discovery.
func Refresh(ctx context.Context, st *store.Store, opts Options) (Summary, error) {
	var sum Summary
	feeds, err := st.ListFeeds()
	if err != nil {
		return sum, err
	}

	for _, f := range feeds {
		sum.FeedsChecked++
		res, err := feed.Fetch(ctx, f.URL, f.ETag, f.LastModified)
		if err != nil {
			sum.FeedsErrored++
			_ = st.UpdateFeedFetchMeta(f.ID, f.ETag, f.LastModified, "error", err.Error())
			continue
		}
		_ = st.UpdateFeedFetchMeta(f.ID, res.ETag, res.LastModified, "ok", "")
		if res.Title != "" || res.SiteURL != "" {
			_ = st.SetFeedMeta(f.ID, res.Title, res.SiteURL)
		}
		if res.NotModified {
			continue
		}
		for _, it := range res.Items {
			it.FeedID = f.ID
			inserted, err := st.UpsertItem(it)
			if err != nil {
				return sum, err
			}
			if inserted {
				sum.NewItems++
			} else {
				// Existing row: fill in an image if it didn't have one (e.g. stored
				// before image support, or the feed only just added a thumbnail).
				_ = st.BackfillItemImage(f.ID, it.GUID, it.ImageURL)
			}
		}
	}

	if opts.Discover {
		ds, err := discoverPass(ctx, st)
		if err != nil {
			return sum, err
		}
		sum.Discovery = ds
	}
	return sum, nil
}

// maxDiscoveryItemsPerPass bounds how many stored items a single pass mines.
const maxDiscoveryItemsPerPass = 800

// discoverPass mines the not-yet-processed stored items (the existing backlog
// plus anything just fetched) for new feeds, then marks them processed so each
// item contributes to a candidate's score at most once.
func discoverPass(ctx context.Context, st *store.Store) (discover.Summary, error) {
	items, err := st.UndiscoveredItems(maxDiscoveryItemsPerPass)
	if err != nil {
		return discover.Summary{}, err
	}
	if len(items) == 0 {
		return discover.Summary{}, nil
	}

	// Group items by feed into discovery sources.
	order := []int64{}
	byFeed := map[int64]*discover.Source{}
	var ids []int64
	for _, it := range items {
		ids = append(ids, it.ID)
		src := byFeed[it.FeedID]
		if src == nil {
			siteURL := it.FeedSiteURL
			if siteURL == "" {
				siteURL = it.FeedURL
			}
			src = &discover.Source{FeedURL: it.FeedURL, SiteURL: siteURL}
			byFeed[it.FeedID] = src
			order = append(order, it.FeedID)
		}
		src.Items = append(src.Items, it)
	}
	sources := make([]discover.Source, 0, len(order))
	for _, fid := range order {
		sources = append(sources, *byFeed[fid])
	}

	sum, err := discover.Process(ctx, st, sources)
	if err != nil {
		return sum, err
	}
	if err := st.MarkItemsDiscovered(ids); err != nil {
		return sum, err
	}
	return sum, nil
}
