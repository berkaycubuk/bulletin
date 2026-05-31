package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// TestAdjacentItems verifies prev/next walk the same newest-first order as
// ListItems, with nil neighbours at the ends and the filter respected.
func TestAdjacentItems(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	feedID, _, err := st.AddFeed("https://example.com/feed", "Example", "https://example.com")
	if err != nil {
		t.Fatalf("add feed: %v", err)
	}

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	const total = 6
	for i := range total {
		guid := "g" + string(rune('a'+i))
		pub := sql.NullTime{Time: base.Add(time.Duration(i) * time.Hour), Valid: true}
		if _, err := st.UpsertItem(Item{FeedID: feedID, GUID: guid, Title: guid, PublishedAt: pub}); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	all, err := st.ListItems(ItemFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != total {
		t.Fatalf("got %d items, want %d", len(all), total)
	}

	// For every item, the prev neighbour must be the one before it in the list
	// (newer) and next the one after (older); ends are nil.
	for i, it := range all {
		prev, next, err := st.AdjacentItems(it, ItemFilter{})
		if err != nil {
			t.Fatalf("adjacent %d: %v", i, err)
		}
		if i == 0 {
			if prev != nil {
				t.Fatalf("item 0 prev = %q, want nil", prev.GUID)
			}
		} else if prev == nil || prev.ID != all[i-1].ID {
			t.Fatalf("item %d prev mismatch: got %v, want %q", i, prev, all[i-1].GUID)
		}
		if i == total-1 {
			if next != nil {
				t.Fatalf("last item next = %q, want nil", next.GUID)
			}
		} else if next == nil || next.ID != all[i+1].ID {
			t.Fatalf("item %d next mismatch: got %v, want %q", i, next, all[i+1].GUID)
		}
	}

	// With an unread filter, a read item's neighbours skip over it: mark the
	// middle item read and confirm its former neighbours point past it.
	mid := all[2]
	if err := st.SetRead(mid.ID, true); err != nil {
		t.Fatalf("set read: %v", err)
	}
	prev, _, err := st.AdjacentItems(all[3], ItemFilter{UnreadOnly: true})
	if err != nil {
		t.Fatalf("adjacent unread: %v", err)
	}
	if prev == nil || prev.ID != all[1].ID {
		t.Fatalf("unread prev mismatch: got %v, want %q (skipping read %q)", prev, all[1].GUID, mid.GUID)
	}
}
