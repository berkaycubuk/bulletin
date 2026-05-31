package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const realChannelID = "UC_x5XG1OV2P6uZZ5FSM9Ttw" // 24 chars: UC + 22

func TestYoutubeRef(t *testing.T) {
	feed := channelFeedURL(realChannelID)
	site := channelSiteURL(realChannelID)
	tests := []struct {
		name, in       string
		wantKey        string
		wantDirectFeed string
		wantOK         bool
	}{
		{"channel", "https://www.youtube.com/channel/" + realChannelID, "yt:channel:" + realChannelID, feed, true},
		{"feeds url", feed, "yt:channel:" + realChannelID, feed, true},
		{"watch", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "yt:video:dQw4w9WgXcQ", "", true},
		{"youtu.be", "https://youtu.be/dQw4w9WgXcQ", "yt:video:dQw4w9WgXcQ", "", true},
		{"shorts", "https://www.youtube.com/shorts/dQw4w9WgXcQ", "yt:video:dQw4w9WgXcQ", "", true},
		{"handle", "https://www.youtube.com/@SomeChannel", "yt:handle:@SomeChannel", "", true},
		{"handle with tab suffix", "https://www.youtube.com/@AcquiredFM/videos", "yt:handle:@AcquiredFM", "", true},
		{"user", "https://www.youtube.com/user/GoogleDevelopers", "yt:user:GoogleDevelopers", "", true},
		{"c path", "https://www.youtube.com/c/GoogleDevelopers", "yt:c:GoogleDevelopers", "", true},
		{"m host", "https://m.youtube.com/watch?v=dQw4w9WgXcQ", "yt:video:dQw4w9WgXcQ", "", true},
		{"search page", "https://www.youtube.com/results?search_query=go", "", "", false},
		{"trending feed", "https://www.youtube.com/feed/trending", "", "", false},
		{"not youtube", "https://example.com/channel/foo", "", "", false},
		{"bad channel id", "https://www.youtube.com/channel/notarealid", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, _, directFeed, ok := youtubeRef(tt.in)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if key != tt.wantKey {
				t.Errorf("key = %q, want %q", key, tt.wantKey)
			}
			if directFeed != tt.wantDirectFeed {
				t.Errorf("directFeed = %q, want %q", directFeed, tt.wantDirectFeed)
			}
		})
	}
	// channel and feeds-url forms must collapse to the same key (dedup).
	k1, _, _, _ := youtubeRef(site)
	k2, _, _, _ := youtubeRef(feed)
	if k1 != k2 {
		t.Errorf("channel and feeds URL keys differ: %q vs %q", k1, k2)
	}
}

func TestIsYouTubeHost(t *testing.T) {
	yes := []string{
		"https://www.youtube.com/watch?v=x",
		"https://youtu.be/x",
		"https://m.youtube.com/x",
		"https://music.youtube.com/x",
	}
	no := []string{"https://example.com", "https://notyoutube.com.evil.com", "ftp://youtube.com"}
	for _, u := range yes {
		if !isYouTubeHost(u) {
			t.Errorf("isYouTubeHost(%q) = false, want true", u)
		}
	}
	for _, u := range no {
		if isYouTubeHost(u) {
			t.Errorf("isYouTubeHost(%q) = true, want false", u)
		}
	}
}

func TestChannelIDExtraction(t *testing.T) {
	if got := channelIDFromFeedURL(channelFeedURL(realChannelID)); got != realChannelID {
		t.Errorf("channelIDFromFeedURL = %q, want %q", got, realChannelID)
	}
	if got := channelIDFromSiteURL(channelSiteURL(realChannelID)); got != realChannelID {
		t.Errorf("channelIDFromSiteURL = %q, want %q", got, realChannelID)
	}
	if got := channelIDFromFeedURL("https://www.youtube.com/feeds/videos.xml?channel_id=bad"); got != "" {
		t.Errorf("channelIDFromFeedURL(bad) = %q, want empty", got)
	}
}

func TestSubscribedAndDecidedChannels(t *testing.T) {
	subs := subscribedChannels(map[string]bool{
		channelFeedURL(realChannelID): true,
		"https://example.com/feed":    true,
	})
	if !subs[realChannelID] || len(subs) != 1 {
		t.Errorf("subscribedChannels = %v", subs)
	}
	decided := decidedChannels(map[string]string{
		channelSiteURL(realChannelID):              "dismissed",
		channelSiteURL("UC0000000000000000000001"): "pending", // pending must be ignored
		"https://example.com/":                     "approved",
	})
	if !decided[realChannelID] || len(decided) != 1 {
		t.Errorf("decidedChannels = %v", decided)
	}
}

func TestResolveChannelID(t *testing.T) {
	// A page that embeds the channel's RSS alternate link, as YouTube does.
	page := `<html><head>
	  <link rel="alternate" type="application/rss+xml" title="RSS"
	        href="https://www.youtube.com/feeds/videos.xml?channel_id=` + realChannelID + `">
	  </head><body>hi</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	if got := resolveChannelID(context.Background(), srv.URL); got != realChannelID {
		t.Errorf("resolveChannelID = %q, want %q", got, realChannelID)
	}

	// channelId JSON fallback (watch pages embed this).
	jsonPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><script>var x = {"channelId":"` + realChannelID + `"};</script></body></html>`))
	}))
	defer jsonPage.Close()
	if got := resolveChannelID(context.Background(), jsonPage.URL); got != realChannelID {
		t.Errorf("resolveChannelID (json) = %q, want %q", got, realChannelID)
	}
}
