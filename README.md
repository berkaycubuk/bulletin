# Bulletin

A simple, lightweight RSS reader with **feed discovery**, shipped as a single Go
binary. It fetches your feeds, mines the content for *new* feeds worth following,
and serves an optional web UI with a daily "newspaper" digest.

## Why it's different

Most readers only show you what you already subscribe to. Bulletin also **discovers
new sources**: after each refresh it scans the content of your feeds for declared
feed links and outbound/blogroll links, probes those sites for feeds, and ranks
candidates by how many of your existing feeds point to them. You approve the ones
you want.

## Screenshots

**Newspaper** — the daily digest front page, with discovered feeds in the sidebar.

![Newspaper digest](docs/screenshots/newspaper.png)

**Reader** — a focused, distraction-free view of a single article.

![Reader view](docs/screenshots/reader.png)

**Feeds** — add and manage your subscriptions, with unread counts.

![Feeds list](docs/screenshots/feeds.png)

**Discover** — feeds found in what you already read, ranked and ready to follow.

![Discovered feeds](docs/screenshots/discover.png)

## Install

```sh
go build -o bulletin .
# optionally: mv bulletin /usr/local/bin/
```

No runtime dependencies — the SQLite database, web server, and UI assets are all
embedded in the binary.

## Quick start

```sh
bulletin add https://news.ycombinator.com/rss   # a feed URL …
bulletin add https://example.com                # … or a site URL (feed auto-detected)
bulletin refresh                                # fetch everything + discover new feeds
bulletin discover                               # see what was discovered
bulletin discover approve 3                     # subscribe to a discovery
bulletin web --open                             # launch the web UI in your browser
```

## CLI

| Command | Description |
| --- | --- |
| `bulletin add <url>` | Subscribe to a feed (feed URL, or a site URL to auto-detect). |
| `bulletin list` | List feeds with unread counts. |
| `bulletin remove <id\|url>` | Unsubscribe. |
| `bulletin refresh [--no-discover]` | Fetch all feeds (conditional GET) and run discovery. |
| `bulletin read [--feed id] [--unread] [--limit n]` | List recent items in the terminal. |
| `bulletin discover` | List discovered feeds, ranked by score. |
| `bulletin discover approve <id>` / `dismiss <id>` | Act on a discovery. |
| `bulletin web [--port 8080] [--addr 127.0.0.1] [--open]` | Launch the web UI. |

Global flag: `--db <path>` (or `$BULLETIN_DB`) overrides the database location.
Default: `~/.config/bulletin/bulletin.db`.

## Web UI

- **Newspaper** (home): everything fetched, laid out as a multi-column front page
  grouped by source, with a day/week toggle and date switcher to browse past
  editions. A sidebar surfaces newly discovered feeds.
- **Reader**: focused unread / starred / all list, mark read & star in place.
- **Feeds**: add and remove subscriptions.
- **Discover**: the discovery inbox — follow or dismiss candidates.

While the web UI is running it refreshes feeds (and discovers) every 30 minutes.

## How discovery works

1. Each stored item is mined once: declared `<link rel="alternate">` feeds and
   outbound `<a href>` links are extracted from its content.
2. External domains (not already subscribed/decided) are probed for a feed — first
   the page's declared feed link, then common paths (`/feed`, `/rss.xml`,
   `/atom.xml`, …) — and each candidate is validated as a real feed with entries.
3. Candidates are scored by how many of your feeds link to them and stored as
   pending discoveries. A `probe_cache` avoids re-probing the same domain (7-day
   TTL), and probing is bounded and polite (single level, capped per run).

## Layout

```
main.go                 CLI entry point
internal/store          SQLite schema + queries
internal/feed           fetch + parse (RSS/Atom/JSON via gofeed)
internal/discover       link extraction, probing, scoring
internal/runner         orchestrates refresh + discovery, shared subscribe
internal/cli            cobra commands
internal/web            HTTP server, templates, embedded assets
```

## License

[MIT](LICENSE) © Berkay Çubuk
