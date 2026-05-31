// Package discover finds new feeds by analyzing the content of feeds you
// already follow: it extracts declared feed links and outbound links, probes
// those sites for feeds, and scores candidates by how many sources link to them.
package discover

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/berkaycubuk/bulletin/internal/feed"
	"github.com/berkaycubuk/bulletin/internal/store"
	"github.com/mmcdole/gofeed"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

const (
	// probeTTL is how long a probed domain stays cached before re-probing.
	probeTTL = 7 * 24 * time.Hour
	// maxProbesPerRun bounds outbound network calls per discovery pass.
	maxProbesPerRun = 30
	// probeConcurrency bounds how many domains are probed at once.
	probeConcurrency = 12
	// probeBudget caps the total time spent probing a single domain across all
	// its candidate paths, so one slow host can't stall the whole pass.
	probeBudget = 18 * time.Second
	maxBody     = 16 << 20
)

var httpClient = &http.Client{Timeout: 8 * time.Second}

// commonPaths are tried when a site declares no feed link.
var commonPaths = []string{"/feed", "/feed.xml", "/rss", "/rss.xml", "/atom.xml", "/index.xml", "/feed/"}

// Source is the content of one subscribed feed, fed into a discovery pass.
type Source struct {
	FeedURL string
	SiteURL string
	Items   []store.Item
}

// Summary reports what a discovery pass did.
type Summary struct {
	Probed     int
	Found      int
	Candidates int
}

// candidate aggregates the signals pointing at one external domain.
type candidate struct {
	domain   string
	sources  map[string]bool // distinct source feed URLs linking here
	feedHint string          // an explicitly declared feed URL, if any
	sampleP  string          // a sample page URL on the domain
}

// Process runs a discovery pass over freshly fetched items and records
// candidates in the store. It only probes domains not already subscribed,
// not already decided, and not probed within probeTTL.
func Process(ctx context.Context, st *store.Store, sources []Source) (Summary, error) {
	var sum Summary

	subscribed, err := st.SubscribedURLs()
	if err != nil {
		return sum, err
	}
	subscribedDomains := domainsOf(subscribed)

	decided, err := st.DiscoveryStatuses()
	if err != nil {
		return sum, err
	}
	subscribedCh := subscribedChannels(subscribed)
	decidedCh := decidedChannels(decided)

	candidates := map[string]*candidate{}
	ytCandidates := map[string]*ytCandidate{}
	for _, src := range sources {
		srcDomain := registrableDomain(firstNonEmpty(src.SiteURL, src.FeedURL))
		for _, it := range src.Items {
			feedLinks, pageLinks := ExtractLinks(it.ContentHTML)
			feedLinks = resolveAll(it.Link, feedLinks)
			pageLinks = resolveAll(it.Link, pageLinks)

			for _, fl := range feedLinks {
				if isYouTubeHost(fl) {
					addYouTubeCandidate(ytCandidates, fl, src.FeedURL)
					continue
				}
				dom := registrableDomain(fl)
				if dom == "" || subscribedDomains[dom] {
					continue
				}
				c := getCandidate(candidates, dom)
				c.sources[src.FeedURL] = true
				if c.feedHint == "" {
					c.feedHint = fl
				}
			}
			for _, pl := range pageLinks {
				if isYouTubeHost(pl) {
					addYouTubeCandidate(ytCandidates, pl, src.FeedURL)
					continue
				}
				dom := registrableDomain(pl)
				if dom == "" || dom == srcDomain || subscribedDomains[dom] {
					continue
				}
				c := getCandidate(candidates, dom)
				c.sources[src.FeedURL] = true
				if c.sampleP == "" {
					c.sampleP = pl
				}
			}
		}
	}
	sum.Candidates = len(candidates) + len(ytCandidates)

	// Decide what to probe vs. serve from cache (DB reads happen serially here).
	type job struct {
		c     *candidate
		start string
		delta int
	}
	var toProbe []job
	type hit struct {
		siteURL, feedURL, title string
		delta                   int
	}
	var cacheHits []hit

	for dom, c := range candidates {
		if len(toProbe) >= maxProbesPerRun {
			break
		}
		if isDecidedDomain(decided, dom) {
			continue
		}
		delta := len(c.sources)
		if delta < 1 {
			delta = 1
		}
		cached, fresh, err := st.ProbeFresh(dom, probeTTL)
		if err != nil {
			return sum, err
		}
		if fresh {
			if cached == "" {
				continue // recently probed, no feed found
			}
			cacheHits = append(cacheHits, hit{
				siteURL: homepage(firstNonEmpty(c.sampleP, c.feedHint, "https://"+dom)),
				feedURL: cached, delta: delta,
			})
			continue
		}
		toProbe = append(toProbe, job{c: c, start: firstNonEmpty(c.feedHint, c.sampleP, "https://"+dom), delta: delta})
	}
	sum.Probed = len(toProbe)

	// Probe candidates concurrently; network only, no DB access in workers.
	type probeResult struct {
		domain                  string
		siteURL, feedURL, title string
		delta                   int
		timedOut                bool
	}
	results := make([]probeResult, len(toProbe))
	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup
	for i, j := range toProbe {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, j job) {
			defer wg.Done()
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, probeBudget)
			defer cancel()
			feedURL, title := ProbeForFeed(pctx, j.start)
			results[i] = probeResult{
				domain:  registrableDomain(j.start),
				siteURL: homepage(j.start),
				feedURL: feedURL, title: title, delta: j.delta,
				timedOut: feedURL == "" && pctx.Err() != nil,
			}
		}(i, j)
	}
	wg.Wait()

	// Persist outcomes serially (store serializes writes anyway).
	for _, h := range cacheHits {
		if err := st.UpsertDiscovery(h.siteURL, h.feedURL, h.title, h.delta); err != nil {
			return sum, err
		}
		sum.Found++
	}
	for _, r := range results {
		if r.timedOut {
			continue // don't cache a transient timeout as "no feed"; retry next pass
		}
		_ = st.RecordProbe(r.domain, r.feedURL)
		if r.feedURL == "" {
			continue
		}
		if err := st.UpsertDiscovery(r.siteURL, r.feedURL, r.title, r.delta); err != nil {
			return sum, err
		}
		sum.Found++
	}

	// YouTube channels share one domain, so they're resolved on a separate,
	// per-channel track rather than through the domain probe above.
	ytProbed, ytFound, err := processYouTube(ctx, st, ytCandidates, subscribedCh, decidedCh)
	if err != nil {
		return sum, err
	}
	sum.Probed += ytProbed
	sum.Found += ytFound

	return sum, nil
}

// ProbeForFeed attempts to find a feed reachable from startURL. It checks the
// page's declared <link rel="alternate"> feeds, then common feed paths,
// validating each candidate actually parses as a feed. Returns "" if none.
func ProbeForFeed(ctx context.Context, startURL string) (feedURL, title string) {
	// YouTube channels need channel-ID resolution, not homepage/path probing:
	// a pasted channel/handle/video URL maps to feeds/videos.xml?channel_id=...
	if isYouTubeHost(startURL) {
		if _, refURL, directFeed, ok := youtubeRef(startURL); ok {
			return resolveAndValidateYT(ctx, &ytCandidate{refURL: refURL, directFeed: directFeed})
		}
		return "", ""
	}

	// 1. Maybe startURL is itself a feed.
	if t, ok := validateFeed(ctx, startURL); ok {
		return startURL, t
	}

	home := homepage(startURL)
	body, base := getHTML(ctx, home)
	if body != "" {
		for _, link := range declaredFeeds(body, base) {
			if t, ok := validateFeed(ctx, link); ok {
				return link, t
			}
		}
	}

	// 2. Common paths off the homepage.
	for _, p := range commonPaths {
		u := strings.TrimRight(home, "/") + p
		if t, ok := validateFeed(ctx, u); ok {
			return u, t
		}
	}
	return "", ""
}

// ExtractLinks parses an HTML fragment and returns declared feed links
// (<link rel="alternate" type="...rss/atom/json...">) and page links (<a href>).
func ExtractLinks(htmlStr string) (feedLinks, pageLinks []string) {
	if strings.TrimSpace(htmlStr) == "" {
		return nil, nil
	}
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return nil, nil
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				if href := attr(n, "href"); href != "" {
					pageLinks = append(pageLinks, href)
				}
			case "link":
				if isFeedLink(n) {
					if href := attr(n, "href"); href != "" {
						feedLinks = append(feedLinks, href)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return feedLinks, pageLinks
}

// --- helpers ---

func declaredFeeds(htmlStr, base string) []string {
	feeds, _ := ExtractLinks(htmlStr)
	return resolveAll(base, feeds)
}

func isFeedLink(n *html.Node) bool {
	rel := strings.ToLower(attr(n, "rel"))
	typ := strings.ToLower(attr(n, "type"))
	if !strings.Contains(rel, "alternate") {
		return false
	}
	if strings.Contains(typ, "oembed") {
		return false // WordPress oembed endpoints are not feeds
	}
	return strings.Contains(typ, "rss") || strings.Contains(typ, "atom") ||
		strings.Contains(typ, "feed+json") || strings.Contains(typ, "feed")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// getHTML fetches a URL and returns its body (only if HTML-ish) plus its base URL.
func getHTML(ctx context.Context, rawurl string) (body, base string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return "", rawurl
	}
	req.Header.Set("User-Agent", feed.UserAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", rawurl
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", rawurl
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", rawurl
	}
	return string(b), resp.Request.URL.String()
}

// validateFeed fetches a candidate URL and reports whether it parses as a feed.
func validateFeed(ctx context.Context, rawurl string) (title string, ok bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", feed.UserAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", false
	}
	parsed, err := gofeed.NewParser().ParseString(string(b))
	if err != nil || parsed == nil || parsed.FeedType == "" {
		return "", false
	}
	// Require actual entries: gofeed leniently accepts some non-feed JSON
	// (e.g. oembed/REST responses) that have no items.
	if len(parsed.Items) == 0 {
		return "", false
	}
	return strings.TrimSpace(parsed.Title), true
}

func getCandidate(m map[string]*candidate, dom string) *candidate {
	c := m[dom]
	if c == nil {
		c = &candidate{domain: dom, sources: map[string]bool{}}
		m[dom] = c
	}
	return c
}

// homepage reduces a URL to scheme://host/.
func homepage(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil || u.Host == "" {
		return rawurl
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + u.Host + "/"
}

// registrableDomain returns the eTLD+1 of a URL (e.g. "blog.example.co.uk" -> "example.co.uk").
func registrableDomain(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil || u.Host == "" {
		return ""
	}
	host := u.Hostname()
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return d
}

func resolveAll(base string, links []string) []string {
	b, err := url.Parse(base)
	out := make([]string, 0, len(links))
	for _, l := range links {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "mailto:") || strings.HasPrefix(l, "javascript:") {
			continue
		}
		ref, err2 := url.Parse(l)
		if err2 != nil {
			continue
		}
		if err == nil && !ref.IsAbs() {
			ref = b.ResolveReference(ref)
		}
		if ref.Scheme != "http" && ref.Scheme != "https" {
			continue
		}
		out = append(out, ref.String())
	}
	return out
}

func domainsOf(urls map[string]bool) map[string]bool {
	out := map[string]bool{}
	for u := range urls {
		if d := registrableDomain(u); d != "" {
			out[d] = true
		}
	}
	return out
}

func isDecidedDomain(decided map[string]string, dom string) bool {
	for site, status := range decided {
		if status == "pending" {
			continue // pending may still accumulate score
		}
		if registrableDomain(site) == dom {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
