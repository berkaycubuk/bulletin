// Package cli defines the command-line interface.
package cli

import (
	"fmt"
	"os"
	"strconv"
	"text/tabwriter"

	"github.com/berkaycubuk/bulletin/internal/runner"
	"github.com/berkaycubuk/bulletin/internal/store"
	"github.com/berkaycubuk/bulletin/internal/web"
	"github.com/spf13/cobra"
)

var dbPath string

// Execute runs the root command.
func Execute() error {
	root := &cobra.Command{
		Use:   "bulletin",
		Short: "A simple, lightweight RSS reader with feed discovery",
		Long: "bulletin is a single-binary RSS reader. It fetches feeds, discovers new\n" +
			"feeds from the content you already follow, and serves an optional web UI.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&dbPath, "db", store.DefaultPath(), "path to the database file")

	root.AddCommand(addCmd(), listCmd(), removeCmd(), refreshCmd(), readCmd(), discoverCmd(), webCmd())
	return root.Execute()
}

func openStore() (*store.Store, error) {
	return store.Open(dbPath)
}

func addCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <url>",
		Short: "Subscribe to a feed (a feed URL or a site URL to auto-detect)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			id, title, created, err := runner.Subscribe(cmd.Context(), st, args[0])
			if err != nil {
				return err
			}
			if !created {
				fmt.Printf("already subscribed: %s (id %d)\n", title, id)
				return nil
			}
			fmt.Printf("subscribed: %s (id %d)\n", title, id)
			return nil
		},
	}
}

func listCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List subscribed feeds",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			feeds, err := st.ListFeeds()
			if err != nil {
				return err
			}
			if len(feeds) == 0 {
				fmt.Println("no feeds yet — add one with: bulletin add <url>")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tUNREAD\tLAST FETCHED\tTITLE\tURL")
			for _, f := range feeds {
				last := "never"
				if f.LastFetched.Valid {
					last = f.LastFetched.Time.Local().Format("2006-01-02 15:04")
				}
				title := f.Title
				if title == "" {
					title = "(untitled)"
				}
				status := ""
				if f.Status == "error" {
					status = " [error]"
				}
				fmt.Fprintf(w, "%d\t%d\t%s\t%s%s\t%s\n", f.ID, f.UnreadCount, last, title, status, f.URL)
			}
			return w.Flush()
		},
	}
}

func removeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id|url>",
		Short: "Unsubscribe from a feed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			if err := st.RemoveFeed(args[0]); err != nil {
				if err == store.ErrNotFound {
					return fmt.Errorf("no such feed: %s", args[0])
				}
				return err
			}
			fmt.Println("removed:", args[0])
			return nil
		},
	}
}

func refreshCmd() *cobra.Command {
	var noDiscover bool
	cmd := &cobra.Command{
		Use:   "refresh",
		Short: "Fetch all feeds and discover new ones",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			sum, err := runner.Refresh(cmd.Context(), st, runner.Options{Discover: !noDiscover})
			if err != nil {
				return err
			}
			fmt.Printf("checked %d feeds (%d errored), %d new items\n",
				sum.FeedsChecked, sum.FeedsErrored, sum.NewItems)
			if !noDiscover {
				fmt.Printf("discovery: probed %d sites, %d feeds found\n",
					sum.Discovery.Probed, sum.Discovery.Found)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noDiscover, "no-discover", false, "skip the feed-discovery pass")
	return cmd
}

func readCmd() *cobra.Command {
	var feedID int64
	var unread bool
	var limit int
	cmd := &cobra.Command{
		Use:   "read",
		Short: "List recent items in the terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			items, err := st.ListItems(store.ItemFilter{FeedID: feedID, UnreadOnly: unread, Limit: limit})
			if err != nil {
				return err
			}
			if len(items) == 0 {
				fmt.Println("no items")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, it := range items {
				when := ""
				if it.PublishedAt.Valid {
					when = it.PublishedAt.Time.Local().Format("01-02 15:04")
				}
				mark := " "
				if !it.Read {
					mark = "•"
				}
				fmt.Fprintf(w, "%s\t%s\t[%s]\t%s\n", mark, when, it.FeedTitle, it.Title)
			}
			return w.Flush()
		},
	}
	cmd.Flags().Int64Var(&feedID, "feed", 0, "only items from this feed id")
	cmd.Flags().BoolVar(&unread, "unread", false, "only unread items")
	cmd.Flags().IntVar(&limit, "limit", 50, "max items to show")
	return cmd
}

func discoverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "discover",
		Short: "List feeds discovered from your subscriptions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ds, err := st.ListDiscoveries("pending")
			if err != nil {
				return err
			}
			if len(ds) == 0 {
				fmt.Println("no pending discoveries — run: bulletin refresh")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSCORE\tTITLE\tFEED")
			for _, d := range ds {
				title := d.Title
				if title == "" {
					title = d.SiteURL
				}
				fmt.Fprintf(w, "%d\t%d\t%s\t%s\n", d.ID, d.Score, title, d.FeedURL)
			}
			w.Flush()
			fmt.Println("\napprove with: bulletin discover approve <id>")
			return nil
		},
	}
	cmd.AddCommand(discoverActionCmd("approve"), discoverActionCmd("dismiss"))
	return cmd
}

func discoverActionCmd(action string) *cobra.Command {
	short := "Subscribe to a discovered feed"
	if action == "dismiss" {
		short = "Dismiss a discovered feed"
	}
	return &cobra.Command{
		Use:   action + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid id: %s", args[0])
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			d, err := st.GetDiscovery(id)
			if err != nil {
				if err == store.ErrNotFound {
					return fmt.Errorf("no such discovery: %d", id)
				}
				return err
			}
			if action == "dismiss" {
				if err := st.SetDiscoveryStatus(id, "dismissed"); err != nil {
					return err
				}
				fmt.Println("dismissed:", d.SiteURL)
				return nil
			}
			// approve: subscribe + initial fetch.
			fid, title, _, err := runner.Subscribe(cmd.Context(), st, d.FeedURL)
			if err != nil {
				return err
			}
			_ = st.SetDiscoveryStatus(id, "approved")
			fmt.Printf("subscribed: %s (id %d)\n", title, fid)
			return nil
		},
	}
}

func webCmd() *cobra.Command {
	var port int
	var addr string
	var open bool
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Launch the web UI (newspaper view, reader, management)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			listen := fmt.Sprintf("%s:%d", addr, port)
			return web.Serve(cmd.Context(), st, web.Config{Addr: listen, Open: open})
		},
	}
	cmd.Flags().IntVar(&port, "port", 8080, "port to listen on")
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1", "address to bind")
	cmd.Flags().BoolVar(&open, "open", false, "open the UI in a browser")
	return cmd
}
