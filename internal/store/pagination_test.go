package store

import (
	"path/filepath"
	"testing"
)

// TestListItemsPagination verifies Limit/Offset page through items in the same
// newest-first order, without gaps or overlaps between pages.
func TestListItemsPagination(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	feedID, _, err := st.AddFeed("https://example.com/feed", "Example", "https://example.com")
	if err != nil {
		t.Fatalf("add feed: %v", err)
	}

	const total = 25
	for i := range total {
		guid := "g" + string(rune('a'+i))
		if _, err := st.UpsertItem(Item{FeedID: feedID, GUID: guid, Title: guid}); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	const pageSize = 10
	var paged []string
	for page := 0; ; page++ {
		items, err := st.ListItems(ItemFilter{Limit: pageSize, Offset: page * pageSize})
		if err != nil {
			t.Fatalf("list page %d: %v", page, err)
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			paged = append(paged, it.GUID)
		}
		if len(items) < pageSize {
			break
		}
	}

	if len(paged) != total {
		t.Fatalf("paged %d items, want %d", len(paged), total)
	}
	seen := map[string]bool{}
	for _, g := range paged {
		if seen[g] {
			t.Fatalf("duplicate item %q across pages", g)
		}
		seen[g] = true
	}

	// Paging must match a single unpaginated listing exactly (same order).
	all, err := st.ListItems(ItemFilter{})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != total {
		t.Fatalf("unpaginated returned %d, want %d", len(all), total)
	}
	for i, it := range all {
		if paged[i] != it.GUID {
			t.Fatalf("order mismatch at %d: paged %q vs all %q", i, paged[i], it.GUID)
		}
	}
}

// TestListItemsVideoOnly verifies the VideoOnly filter selects items whose GUID
// or link looks like a YouTube video and excludes plain articles.
func TestListItemsVideoOnly(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	feedID, _, err := st.AddFeed("https://example.com/feed", "Example", "https://example.com")
	if err != nil {
		t.Fatalf("add feed: %v", err)
	}

	items := []Item{
		{GUID: "yt:video:abc123", Link: "https://www.youtube.com/watch?v=abc123", Title: "channel-feed video"},
		{GUID: "post-1", Link: "https://youtu.be/xyz789", Title: "short-link video"},
		{GUID: "post-2", Link: "https://m.youtube.com/watch?v=def456", Title: "mobile watch video"},
		{GUID: "post-3", Link: "https://example.com/blog/hello", Title: "plain article"},
		{GUID: "post-4", Link: "https://example.com/podcast.mp3", Title: "not a video"},
	}
	for _, it := range items {
		it.FeedID = feedID
		if _, err := st.UpsertItem(it); err != nil {
			t.Fatalf("upsert %q: %v", it.GUID, err)
		}
	}

	got, err := st.ListItems(ItemFilter{VideoOnly: true})
	if err != nil {
		t.Fatalf("list videos: %v", err)
	}
	want := map[string]bool{"yt:video:abc123": true, "post-1": true, "post-2": true}
	if len(got) != len(want) {
		t.Fatalf("got %d video items, want %d", len(got), len(want))
	}
	for _, it := range got {
		if !want[it.GUID] {
			t.Errorf("unexpected non-video item in results: %q (%s)", it.GUID, it.Link)
		}
	}
}
