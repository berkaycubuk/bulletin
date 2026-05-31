package discover

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/berkaycubuk/bulletin/internal/store"
)

// YouTube channels all share the youtube.com domain, so the domain-keyed
// discovery track in Process can't tell them apart. This file handles YouTube
// references separately: it keys candidates per channel/video/handle, resolves
// each to the channel's RSS feed (https://www.youtube.com/feeds/videos.xml?
// channel_id=...), and records the channel as a discovery.

var (
	ytChannelID = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	ytVideoID   = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)
	ytHandle    = regexp.MustCompile(`^@[A-Za-z0-9._-]{1,60}$`)

	// Patterns for pulling a channel ID out of a fetched YouTube page.
	reChannelFeed = regexp.MustCompile(`channel_id=(UC[A-Za-z0-9_-]{22})`)
	reChannelID   = regexp.MustCompile(`"(?:channelId|externalId)":"(UC[A-Za-z0-9_-]{22})"`)
	reChannelHref = regexp.MustCompile(`/channel/(UC[A-Za-z0-9_-]{22})`)
)

// ytCandidate aggregates the signals pointing at one YouTube reference (a
// channel, video, or handle) before it's resolved to a channel feed.
type ytCandidate struct {
	key        string          // stable dedup key, e.g. "yt:channel:UC..."
	refURL     string          // a canonical URL to fetch when resolution is needed
	directFeed string          // the feed URL when the channel ID is already known
	sources    map[string]bool // distinct source feed URLs linking here
}

func channelFeedURL(id string) string {
	return "https://www.youtube.com/feeds/videos.xml?channel_id=" + id
}
func channelSiteURL(id string) string { return "https://www.youtube.com/channel/" + id }

// isYouTubeHost reports whether rawurl points at a YouTube host. Such links are
// always kept out of the domain-keyed track so channels don't collapse into a
// single "youtube.com" candidate.
func isYouTubeHost(rawurl string) bool {
	u, err := url.Parse(rawurl)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
	case "youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be":
		return true
	}
	return false
}

// youtubeRef normalizes a YouTube URL into a discovery candidate. It returns
// ok=false for YouTube links that don't name a resolvable channel/video/handle
// (search pages, /feed/trending, etc.). directFeed is set only when the channel
// ID is already in the URL, letting resolution skip the network fetch.
func youtubeRef(rawurl string) (key, refURL, directFeed string, ok bool) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Host == "" {
		return "", "", "", false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")

	if host == "youtu.be" {
		id := strings.Trim(u.Path, "/")
		if ytVideoID.MatchString(id) {
			return "yt:video:" + id, "https://www.youtube.com/watch?v=" + id, "", true
		}
		return "", "", "", false
	}
	if host != "youtube.com" && host != "m.youtube.com" && host != "music.youtube.com" {
		return "", "", "", false
	}

	if strings.HasPrefix(u.Path, "/feeds/videos.xml") {
		if id := u.Query().Get("channel_id"); ytChannelID.MatchString(id) {
			return "yt:channel:" + id, channelSiteURL(id), channelFeedURL(id), true
		}
		return "", "", "", false
	}

	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", "", "", false
	}
	switch parts[0] {
	case "channel":
		if len(parts) >= 2 && ytChannelID.MatchString(parts[1]) {
			id := parts[1]
			return "yt:channel:" + id, channelSiteURL(id), channelFeedURL(id), true
		}
	case "watch":
		if v := u.Query().Get("v"); ytVideoID.MatchString(v) {
			return "yt:video:" + v, "https://www.youtube.com/watch?v=" + v, "", true
		}
	case "shorts", "embed":
		if len(parts) >= 2 && ytVideoID.MatchString(parts[1]) {
			id := parts[1]
			return "yt:video:" + id, "https://www.youtube.com/watch?v=" + id, "", true
		}
	case "user", "c":
		if len(parts) >= 2 {
			return "yt:" + parts[0] + ":" + parts[1], "https://www.youtube.com/" + parts[0] + "/" + parts[1], "", true
		}
	default:
		if ytHandle.MatchString(parts[0]) {
			return "yt:handle:" + parts[0], "https://www.youtube.com/" + parts[0], "", true
		}
	}
	return "", "", "", false
}

// channelIDFromFeedURL extracts the channel ID from a videos.xml feed URL.
func channelIDFromFeedURL(feedURL string) string {
	if feedURL == "" {
		return ""
	}
	u, err := url.Parse(feedURL)
	if err != nil {
		return ""
	}
	if id := u.Query().Get("channel_id"); ytChannelID.MatchString(id) {
		return id
	}
	return ""
}

// channelIDFromSiteURL extracts the channel ID from a /channel/<id> site URL.
func channelIDFromSiteURL(siteURL string) string {
	u, err := url.Parse(siteURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "channel" && ytChannelID.MatchString(parts[1]) {
		return parts[1]
	}
	return ""
}

// subscribedChannels collects the channel IDs of already-subscribed YouTube
// feeds, so discovery doesn't resurface channels you already follow.
func subscribedChannels(urls map[string]bool) map[string]bool {
	out := map[string]bool{}
	for u := range urls {
		if id := channelIDFromFeedURL(u); id != "" {
			out[id] = true
		}
	}
	return out
}

// decidedChannels collects the channel IDs of YouTube discoveries the user has
// already approved or dismissed (pending ones may still accumulate score).
func decidedChannels(decided map[string]string) map[string]bool {
	out := map[string]bool{}
	for site, status := range decided {
		if status == "pending" {
			continue
		}
		if id := channelIDFromSiteURL(site); id != "" {
			out[id] = true
		}
	}
	return out
}

// resolveChannelID fetches a YouTube page (handle, /c/, /user/, or watch URL)
// and pulls the channel ID out of it. YouTube embeds the channel's RSS link and
// channelId JSON in the page, so no API key is needed. Returns "" if not found.
func resolveChannelID(ctx context.Context, pageURL string) string {
	body, _ := getHTML(ctx, pageURL)
	if body == "" {
		return ""
	}
	for _, re := range []*regexp.Regexp{reChannelFeed, reChannelID, reChannelHref} {
		if m := re.FindStringSubmatch(body); m != nil {
			return m[1]
		}
	}
	return ""
}

// resolveAndValidateYT turns a YouTube candidate into a validated channel feed
// URL and title, fetching the page only when the channel ID isn't already known.
func resolveAndValidateYT(ctx context.Context, c *ytCandidate) (feedURL, title string) {
	feedURL = c.directFeed
	if feedURL == "" {
		if id := resolveChannelID(ctx, c.refURL); id != "" {
			feedURL = channelFeedURL(id)
		}
	}
	if feedURL == "" {
		return "", ""
	}
	t, ok := validateFeed(ctx, feedURL)
	if !ok {
		return "", ""
	}
	return feedURL, t
}

// addYouTubeCandidate records that source links to a YouTube reference. Links
// that don't name a resolvable channel/video/handle are ignored (but the caller
// still keeps them out of the domain track).
func addYouTubeCandidate(m map[string]*ytCandidate, rawurl, source string) {
	key, refURL, directFeed, ok := youtubeRef(rawurl)
	if !ok {
		return
	}
	c := m[key]
	if c == nil {
		c = &ytCandidate{key: key, refURL: refURL, directFeed: directFeed, sources: map[string]bool{}}
		m[key] = c
	}
	c.sources[source] = true
}

// processYouTube resolves YouTube candidates to channel feeds and records them
// as discoveries. It mirrors the domain track: cache-fresh candidates are served
// without a network call, the rest are resolved concurrently under probeBudget,
// and persistence happens serially. Returns counts for the run summary.
func processYouTube(ctx context.Context, st *store.Store, cands map[string]*ytCandidate, subscribedCh, decidedCh map[string]bool) (probed, found int, err error) {
	type job struct {
		c     *ytCandidate
		delta int
	}
	var toResolve []job
	type hit struct {
		channelID, feedURL string
		delta              int
	}
	var cacheHits []hit

	for _, c := range cands {
		if len(toResolve) >= maxProbesPerRun {
			break
		}
		delta := len(c.sources)
		if delta < 1 {
			delta = 1
		}
		// When the channel ID is already known, skip a wasted fetch for feeds
		// we already follow or have decided on.
		if id := channelIDFromFeedURL(c.directFeed); id != "" && (subscribedCh[id] || decidedCh[id]) {
			continue
		}
		cached, fresh, e := st.ProbeFresh(c.key, probeTTL)
		if e != nil {
			return probed, found, e
		}
		if fresh {
			if cached == "" {
				continue // recently resolved, no channel found
			}
			id := channelIDFromFeedURL(cached)
			if id == "" || subscribedCh[id] || decidedCh[id] {
				continue
			}
			cacheHits = append(cacheHits, hit{channelID: id, feedURL: cached, delta: delta})
			continue
		}
		toResolve = append(toResolve, job{c: c, delta: delta})
	}
	probed = len(toResolve)

	type result struct {
		key, feedURL, title string
		delta               int
		timedOut            bool
	}
	results := make([]result, len(toResolve))
	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup
	for i, j := range toResolve {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, j job) {
			defer wg.Done()
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, probeBudget)
			defer cancel()
			feedURL, title := resolveAndValidateYT(pctx, j.c)
			results[i] = result{
				key: j.c.key, feedURL: feedURL, title: title, delta: j.delta,
				timedOut: feedURL == "" && pctx.Err() != nil,
			}
		}(i, j)
	}
	wg.Wait()

	for _, h := range cacheHits {
		if e := st.UpsertDiscovery(channelSiteURL(h.channelID), h.feedURL, "", h.delta); e != nil {
			return probed, found, e
		}
		found++
	}
	for _, r := range results {
		if r.timedOut {
			continue // don't cache a transient timeout as "no channel"; retry next pass
		}
		_ = st.RecordProbe(r.key, r.feedURL)
		if r.feedURL == "" {
			continue
		}
		id := channelIDFromFeedURL(r.feedURL)
		if id == "" || subscribedCh[id] || decidedCh[id] {
			continue
		}
		if e := st.UpsertDiscovery(channelSiteURL(id), r.feedURL, r.title, r.delta); e != nil {
			return probed, found, e
		}
		found++
	}
	return probed, found, nil
}
