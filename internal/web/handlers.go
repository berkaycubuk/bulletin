package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/berkaycubuk/bulletin/internal/runner"
	"github.com/berkaycubuk/bulletin/internal/store"
	"golang.org/x/net/html"
)

func (s *server) routes(mux *http.ServeMux) {
	staticHandler := http.FileServer(http.FS(staticFS))
	mux.Handle("GET /static/", staticHandler)

	mux.HandleFunc("GET /", s.handleNewspaper)
	mux.HandleFunc("GET /reader", s.handleReader)
	mux.HandleFunc("GET /video", s.handleVideo)
	mux.HandleFunc("GET /item/{id}", s.handleArticle)
	mux.HandleFunc("POST /item/{id}/read", s.handleToggleRead)
	mux.HandleFunc("POST /item/{id}/star", s.handleToggleStar)
	mux.HandleFunc("GET /feeds", s.handleFeeds)
	mux.HandleFunc("POST /feeds", s.handleAddFeed)
	mux.HandleFunc("POST /feeds/{id}/delete", s.handleDeleteFeed)
	mux.HandleFunc("GET /discover", s.handleDiscover)
	mux.HandleFunc("POST /discover/{id}/approve", s.handleApproveDiscovery)
	mux.HandleFunc("POST /discover/{id}/dismiss", s.handleDismissDiscovery)
	mux.HandleFunc("POST /refresh", s.handleRefresh)
}

// pageData wraps every rendered page with shared chrome fields.
type pageData struct {
	Title         string
	Active        string
	DiscoverCount int
	Data          any
}

func (s *server) render(w http.ResponseWriter, page, title, active string, data any) {
	t := s.tmpl[page]
	if t == nil {
		http.Error(w, "unknown page", http.StatusInternalServerError)
		return
	}
	pd := pageData{Title: title, Active: active, Data: data}
	if n, err := s.pendingCount(); err == nil {
		pd.DiscoverCount = n
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "base", pd); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *server) pendingCount() (int, error) {
	ds, err := s.st.ListDiscoveries("pending")
	return len(ds), err
}

// --- display structs ---

type itemView struct {
	ID        int64
	Title     string
	Link      string
	Image     string
	VideoID   string
	FeedTitle string
	Excerpt   string
	When      string
	Read      bool
	Starred   bool
}

type group struct {
	FeedTitle string
	Items     []itemView
}

// navLink points at a neighbouring article from the reader, used for the
// prev/next ("what's next") controls on the article page.
type navLink struct {
	URL   string
	Title string
}

type newspaperData struct {
	Date        string
	PrevDate    string
	NextDate    string
	IsToday     bool
	Range       string
	Total       int
	Groups      []group
	Discoveries []store.Discovery
}

// --- handlers ---

func (s *server) handleNewspaper(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	now := time.Now()
	dateStr := r.URL.Query().Get("date")
	day, err := time.ParseInLocation("2006-01-02", dateStr, time.Local)
	if err != nil {
		day = now
		dateStr = now.Format("2006-01-02")
	} else {
		dateStr = day.Format("2006-01-02")
	}
	rng := r.URL.Query().Get("range")
	if rng != "week" {
		rng = "day"
	}

	startOfDay := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	var since, until time.Time
	if rng == "week" {
		until = startOfDay.AddDate(0, 0, 1)
		since = until.AddDate(0, 0, -7)
	} else {
		since = startOfDay
		until = startOfDay.AddDate(0, 0, 1)
	}

	items, err := s.st.ListItems(store.ItemFilter{Since: since, Until: until, Limit: 600})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := newspaperData{
		Date:     dateStr,
		PrevDate: day.AddDate(0, 0, -1).Format("2006-01-02"),
		NextDate: day.AddDate(0, 0, 1).Format("2006-01-02"),
		IsToday:  dateStr == now.Format("2006-01-02"),
		Range:    rng,
		Total:    len(items),
		Groups:   groupItems(items),
	}
	if ds, err := s.st.ListDiscoveries("pending"); err == nil {
		if len(ds) > 8 {
			ds = ds[:8]
		}
		data.Discoveries = ds
	}
	s.render(w, "newspaper", "Newspaper", "newspaper", data)
}

const readerPageSize = 50

func (s *server) handleReader(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	view := q.Get("view")
	filter := store.ItemFilter{}
	switch view {
	case "starred":
		filter.StarredOnly = true
	case "all":
		// no filter
	default:
		view = "unread"
		filter.UnreadOnly = true
	}
	var feedID int64
	if fid := q.Get("feed"); fid != "" {
		if id, err := strconv.ParseInt(fid, 10, 64); err == nil {
			feedID = id
			filter.FeedID = id
		}
	}

	page := 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		page = p
	}
	filter.Offset = (page - 1) * readerPageSize
	filter.Limit = readerPageSize + 1 // fetch one extra to detect a next page

	items, err := s.st.ListItems(filter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	hasNext := len(items) > readerPageSize
	if hasNext {
		items = items[:readerPageSize]
	}
	views := make([]itemView, 0, len(items))
	for _, it := range items {
		views = append(views, toItemView(it))
	}

	pageURL := func(p int) string {
		v := url.Values{"view": {view}, "page": {strconv.Itoa(p)}}
		if feedID != 0 {
			v.Set("feed", strconv.FormatInt(feedID, 10))
		}
		return "/reader?" + v.Encode()
	}
	data := struct {
		View    string
		FeedID  int64
		Items   []itemView
		Page    int
		HasPrev bool
		HasNext bool
		PrevURL string
		NextURL string
	}{
		View:    view,
		FeedID:  feedID,
		Items:   views,
		Page:    page,
		HasPrev: page > 1,
		HasNext: hasNext,
		PrevURL: pageURL(page - 1),
		NextURL: pageURL(page + 1),
	}
	s.render(w, "reader", "Reader", "reader", data)
}

const videoGridSize = 48

// handleVideo renders a YouTube-style grid of the video items found across the
// current feeds. By default it leads with the most recently published videos;
// ?sort=shuffle surfaces a random sample to discover older uploads instead. An
// item counts as a video when youtubeID can pull a video ID from its GUID or
// link; thumbnails fall back to YouTube's still when the feed carried none.
func (s *server) handleVideo(w http.ResponseWriter, r *http.Request) {
	sort := r.URL.Query().Get("sort")
	if sort != "shuffle" {
		sort = "latest"
	}
	// Pull more than we show: the SQL filter is approximate, so a few rows may
	// fail youtubeID validation below.
	filter := store.ItemFilter{VideoOnly: true, Limit: videoGridSize * 3}
	filter.Random = sort == "shuffle"
	items, err := s.st.ListItems(filter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	views := make([]itemView, 0, videoGridSize)
	for _, it := range items {
		v := toItemView(it)
		if v.VideoID == "" {
			continue
		}
		if v.Image == "" {
			v.Image = "https://i.ytimg.com/vi/" + v.VideoID + "/hqdefault.jpg"
		}
		views = append(views, v)
		if len(views) >= videoGridSize {
			break
		}
	}
	data := struct {
		Sort  string
		Items []itemView
	}{sort, views}
	s.render(w, "video", "Video", "video", data)
}

func (s *server) handleArticle(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	it, err := s.st.GetItem(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = s.st.SetRead(id, true) // opening marks read
	it.Read = true             // reflect it in the view we just fetched
	when := ""
	if it.PublishedAt.Valid {
		when = it.PublishedAt.Time.Local().Format("Mon, 02 Jan 2006 15:04")
	}
	content := it.ContentHTML
	if strings.TrimSpace(content) == "" {
		content = it.Summary
	}
	data := struct {
		Item    store.Item
		When    string
		Content string
		VideoID string
		BackURL string
		Prev    *navLink
		Next    *navLink
	}{Item: it, When: when, Content: content, VideoID: youtubeID(it)}

	// When the reader or video grid links here it carries its list context
	// (view + feed) so we can offer prev/next navigation through that same list.
	q := r.URL.Query()
	view := q.Get("view")
	active := "reader"
	listURL := "/reader"
	filter := store.ItemFilter{}
	switch view {
	case "starred":
		filter.StarredOnly = true
	case "all":
		// no filter
	case "unread":
		filter.UnreadOnly = true
	case "video":
		filter.VideoOnly = true
		active = "video"
		listURL = "/video"
	default:
		view = ""
	}
	if view != "" {
		var feedID int64
		if fid := q.Get("feed"); fid != "" {
			if id, err := strconv.ParseInt(fid, 10, 64); err == nil {
				feedID = id
				filter.FeedID = id
			}
		}
		ctx := url.Values{"view": {view}}
		if feedID != 0 {
			ctx.Set("feed", strconv.FormatInt(feedID, 10))
		}
		data.BackURL = listURL
		if view != "video" {
			data.BackURL = listURL + "?" + ctx.Encode()
		}
		itemURL := func(target int64) string {
			return "/item/" + strconv.FormatInt(target, 10) + "?" + ctx.Encode()
		}
		if prev, next, err := s.st.AdjacentItems(it, filter); err == nil {
			if prev != nil {
				data.Prev = &navLink{URL: itemURL(prev.ID), Title: prev.Title}
			}
			if next != nil {
				data.Next = &navLink{URL: itemURL(next.ID), Title: next.Title}
			}
		}
	}
	s.render(w, "article", it.Title, active, data)
}

func (s *server) handleToggleRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	it, err := s.st.GetItem(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.st.SetRead(id, !it.Read); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleToggleStar(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	it, err := s.st.GetItem(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.st.SetStarred(id, !it.Starred); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type feedsData struct {
	Feeds []store.Feed
	Error string
	Input string
}

func (s *server) handleFeeds(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.st.ListFeeds()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, "feeds", "Feeds", "feeds", feedsData{Feeds: feeds})
}

func (s *server) handleAddFeed(w http.ResponseWriter, r *http.Request) {
	input := strings.TrimSpace(r.FormValue("url"))
	if input == "" {
		http.Redirect(w, r, "/feeds", http.StatusSeeOther)
		return
	}
	// Detect + subscribe + initial fetch (shared with the CLI's `add`).
	if _, _, _, err := runner.Subscribe(r.Context(), s.st, input); err != nil {
		feeds, _ := s.st.ListFeeds()
		s.render(w, "feeds", "Feeds", "feeds", feedsData{Feeds: feeds, Error: err.Error(), Input: input})
		return
	}
	http.Redirect(w, r, "/feeds", http.StatusSeeOther)
}

func (s *server) handleDeleteFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_ = s.st.RemoveFeed(id)
	http.Redirect(w, r, "/feeds", http.StatusSeeOther)
}

func (s *server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	ds, err := s.st.ListDiscoveries("pending")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, "discover", "Discover", "discover", ds)
}

func (s *server) handleApproveDiscovery(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.st.GetDiscovery(id)
	if err == nil {
		if _, _, _, err := runner.Subscribe(r.Context(), s.st, d.FeedURL); err == nil {
			_ = s.st.SetDiscoveryStatus(id, "approved")
		}
	}
	http.Redirect(w, r, "/discover", http.StatusSeeOther)
}

func (s *server) handleDismissDiscovery(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	_ = s.st.SetDiscoveryStatus(id, "dismissed")
	http.Redirect(w, r, "/discover", http.StatusSeeOther)
}

func (s *server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	_, _ = runner.Refresh(r.Context(), s.st, runner.Options{Discover: true})
	back := r.Header.Get("Referer")
	if back == "" {
		back = "/"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// --- helpers ---

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func groupItems(items []store.Item) []group {
	var groups []group
	index := map[string]int{}
	for _, it := range items {
		g, ok := index[it.FeedTitle]
		if !ok {
			index[it.FeedTitle] = len(groups)
			groups = append(groups, group{FeedTitle: feedLabel(it.FeedTitle)})
			g = len(groups) - 1
		}
		groups[g].Items = append(groups[g].Items, toItemView(it))
	}
	return groups
}

func feedLabel(t string) string {
	if strings.TrimSpace(t) == "" {
		return "(untitled feed)"
	}
	return t
}

func toItemView(it store.Item) itemView {
	when := ""
	if it.PublishedAt.Valid {
		when = humanWhen(it.PublishedAt.Time)
	} else {
		when = humanWhen(it.FetchedAt)
	}
	src := it.ContentHTML
	if strings.TrimSpace(src) == "" {
		src = it.Summary
	}
	return itemView{
		ID:        it.ID,
		Title:     it.Title,
		Link:      it.Link,
		Image:     safeImageURL(it.ImageURL, it.Link),
		VideoID:   youtubeID(it),
		FeedTitle: feedLabel(it.FeedTitle),
		Excerpt:   excerpt(src, 220),
		When:      when,
		Read:      it.Read,
		Starred:   it.Starred,
	}
}

// ytIDPattern matches the character set YouTube uses for video IDs, guarding the
// value before it goes into an embed URL.
var ytIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)

// youtubeID returns the video ID for a YouTube item so the article page can
// embed a player, or "" for non-YouTube items. YouTube feeds carry a stable
// "yt:video:<id>" GUID; we fall back to parsing watch/shorts/youtu.be links.
func youtubeID(it store.Item) string {
	id := ""
	if rest, ok := strings.CutPrefix(it.GUID, "yt:video:"); ok {
		id = rest
	} else if u, err := url.Parse(it.Link); err == nil {
		host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		switch host {
		case "youtu.be":
			id = strings.Trim(u.Path, "/")
		case "youtube.com", "m.youtube.com":
			if v := u.Query().Get("v"); v != "" {
				id = v
			} else if p := strings.Split(strings.Trim(u.Path, "/"), "/"); len(p) == 2 && (p[0] == "shorts" || p[0] == "embed") {
				id = p[1]
			}
		}
	}
	if ytIDPattern.MatchString(id) {
		return id
	}
	return ""
}

// safeImageURL accepts only http(s) thumbnails, resolving a relative URL against
// the item's link. Protocol-relative URLs are upgraded to https. Anything else
// (data:, javascript:, unparseable) is dropped so templates never emit it.
func safeImageURL(raw, base string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		if b, err := url.Parse(base); err == nil {
			u = b.ResolveReference(u)
		}
	}
	switch u.Scheme {
	case "http", "https":
		return u.String()
	case "":
		if u.Host != "" { // protocol-relative //host/path
			u.Scheme = "https"
			return u.String()
		}
	}
	return ""
}

func humanWhen(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h ago"
	default:
		return t.Local().Format("Jan 2, 15:04")
	}
}

// excerpt strips HTML tags to plain text and truncates to n runes.
func excerpt(htmlStr string, n int) string {
	text := stripHTML(htmlStr)
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return strings.TrimSpace(string(runes[:n])) + "…"
}

func stripHTML(htmlStr string) string {
	if strings.TrimSpace(htmlStr) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return htmlStr
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			sb.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return sb.String()
}
