# Emergency Wikipedia

A local-first offline reader for a popular subset of English Wikipedia.

`wiki` builds a SQLite library from Wikimedia pageview rankings, or imports a
ready-made Kiwix ZIM archive, then gives you a terminal UI and a browser UI for
searching, reading, following links, copying, exporting, printing, bookmarking
and keeping a reading history. Everything works without a network once the
library has been built.

```bash
# Build a 10,000-article offline edition
wiki download --top 10000

# Or import a Kiwix pack
wiki zim download top100
wiki zim import ~/.local/share/emergency-wikipedia/wikipedia_en_100_full_*.zim

# Read
wiki              # terminal UI
wiki serve         # web UI at http://127.0.0.1:8080
```

## Features

- **Full-text search** over titles and article text using SQLite FTS5.
- **Article reader** with a compact terminal rendering, quick-facts infoboxes,
  lead images, table of contents, tables, math, references, backlinks and
  missing-article placeholders.
- **Terminal UI** with search, reading, a filtered link picker with fetch-on-demand,
  bookmarks, history, copy, Markdown export and print view.
- **Web UI** with HTMX search, responsive layout, dark/light themes, hierarchical
  bookmark folders,
  copy and export buttons.
- **Offline-first**: no CDN, no remote assets, no background network access while
  reading.
- **Lead images**: downloaded and displayed in the web UI and terminal UI, with
  author, license and source attribution, plus `wiki enrich` for libraries built
  before image support.
- **On-demand fetch**: while online, `wiki fetch "term"` searches Wikipedia,
  caches the result list, and adds the selected article to the local library.
  Missing articles in the web UI also have a **Fetch and open** button.
- **Kiwix import**: read the same kind of ZIM archives used by Kiwix, with a small
  built-in Go ZIM reader.
- **Resumable downloads and updates**: page and ZIM downloads can be interrupted
  and retried.
- **Attribution built in**: every article carries its source URL, revision and
  CC BY-SA 4.0 attribution.

## Install

Requirements: Go 1.26+.

```bash
git clone https://github.com/pbrdmn/emergency-wikipedia.git
cd emergency-wikipedia
make build
make install      # installs to ~/.local/bin/wiki
```

Or:

```bash
go install github.com/pbrdmn/emergency-wikipedia/cmd/wiki@latest
```

Docker:

```bash
docker build -t emergency-wikipedia .
docker run --rm -p 8080:8080 -v wiki-data:/data emergency-wikipedia
```

The repository includes a CI workflow, a multi-arch GoReleaser configuration,
and a distroless Docker image.

The installed executable is named **`wiki`**.

## Commands

### Build a library

```bash
wiki download --top 10000 --months 60 --jobs 4
wiki download --preset emergency
wiki download --preset medical
wiki download --preset survival
```

Presets use curated article lists for emergency, medical or survival use. The
default source is the Wikimedia pageview API. The tool unions monthly
top-1000 rankings, filters utility namespaces and redirects, resolves canonical
article titles, fetches parsed article HTML, and stores normalized text, HTML,
links and search data in SQLite.

Useful flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--top` | `10000` | Maximum number of articles |
| `--months` | `60` | Months of pageview data to rank |
| `--jobs` | `4` | Parallel article fetches |
| `--refresh` | `false` | Re-fetch articles already in the library |
| `--progress` | `auto` | `auto`, `plain`, or `none` |
| `--media` | `lead` | `lead` for lead images, `none` for text-only |
| `--edition` | `default` | Edition name in the database |
| `--db` | XDG data path | Database path |

The build is resumable: if interrupted, run the same command again. Existing articles are skipped unless `--refresh` is used.

Refresh only changed articles later with:

```bash
wiki update
wiki update --top 10000 --months 60
```

The command reports four phases: pageview ranking, title resolution, article fetching, and link/search indexing. Use `--progress plain` for line-based logs or `--progress none` for no progress output. Run `wiki download --help` for full flag descriptions and examples.

### Fetch from the web UI

Opening a link to an article that is not in the library shows a missing page with
a **Fetch and open** button. While online, it downloads and caches the article,
then redirects to the local reader. The button shows a fetching indicator and
the server logs fetch start/success/failure events. Use `wiki serve --log-requests`
for request logging. Fetch requests are protected by a same-origin check and
deduplicated by title.

### Link picker

Inside an article, press `l` or `L`:

```text
j/k      select
l/Enter  open an available link
f        fetch a missing article and open it
m        show/hide missing links
/        filter links
h        back
```

Missing links are hidden by default so the offline-available links stay useful.

Press `a` in the link picker to fetch **all missing links from the current
article** in the background. Progress appears in the status line. When the job
finishes, link targets and backlinks are refreshed automatically.

The web article page has a matching **Fetch missing links** button. It opens a
background job page with a live progress bar.

The web UI includes a PWA manifest and service worker for installable/offline
shell behavior. Visited articles and images are cached at runtime, and the
bookmarks page has a “Cache bookmarks for offline” action. `GET /api/stats` exposes a small JSON summary.

For access beyond localhost, require a token:

```bash
wiki serve --addr 0.0.0.0:8080 --token secret
# or set WIKI_TOKEN
```

The first request can authenticate with `?token=secret`, which sets a
`wiki_token` cookie. Bearer-token requests are also supported.

The web footer shows the number of running jobs and links to `/jobs`, which lists
running and recent background jobs with source article, progress, rate/ETA and
last-update time. Stale jobs are marked interrupted. Interrupted jobs can be
resumed, and any job can be removed with the `×` action.

### Emergency page

`/emergency` lists a curated emergency reference page with a prominent
“call emergency services first” disclaimer and links to locally available
topics. Each topic is a normal article and can be read or printed with the standard
article print action. A **Fetch/update all emergency topics** button starts a
background job that fetches or refreshes the entire curated emergency list.

### Add lead images to an existing library

```bash
wiki enrich
wiki enrich --limit 100
```

This uses batched Wikimedia `pageimages` queries to add lead images without
re-downloading article HTML. It also works for libraries imported from Kiwix.

### Read

```bash
wiki                      # TUI
wiki serve                # web UI
wiki serve --addr 0.0.0.0:8080 --token secret --open=false
wiki tui
```

### Search, read and copy

```bash
wiki search "antibiotic resistance"
wiki search "black hole" --json
wiki show "Black hole"
wiki show "Black hole" --format md
wiki copy "Black hole" --format md > black-hole.md
wiki random
```

Search supports filters:

```text
title:netflix
bookmarked:true
recent:7d
folder:Emergency medicine/CPR
```

`folder:` matches a folder path and its subfolders. `collection:NAME` is kept
as a temporary alias for older searches.

Searches with no results fall back to typo-tolerant title suggestions.

Recent searches are stored locally and shown on the web/TUI home screen.
Press `Ctrl+F` while reading in the TUI to find text inside the article. Saved
searches are managed with:

```bash
wiki saved add "title:netflix bookmarked:true"
wiki saved list
wiki saved remove "title:netflix bookmarked:true"
```

`wiki search` is local and offline. `wiki fetch` is online acquisition:

```bash
wiki fetch "black hole"
wiki fetch "black hole" --first --no-show
wiki fetch "anberlin" --all
wiki fetch "black hole" --offline
wiki fetch "black hole" --refresh
```

In interactive mode, choose a numbered result or enter `0` to cache all displayed
results. `--all` does the same non-interactively. Already-cached results are
skipped.

The selected article is normalized, indexed, linked, and stored in the same
edition. Search result lists are cached in SQLite for offline reuse.

### Bookmark folders

Bookmarks live in one hierarchical tree. Folders can be nested to any depth, and
an article may appear in more than one folder. Each folder has a manual order,
and the web UI supports moving, renaming and deleting folders and bookmarks as
well as folder export and search within bookmarks.

```bash
wiki folder create "Emergency medicine"
wiki folder create "Emergency medicine/CPR"
wiki folder list
wiki folder show "Emergency medicine"
wiki folder rename "Emergency medicine/CPR" "Cardiopulmonary resuscitation"
wiki folder move "Emergency medicine/CPR" "Emergency medicine"
wiki folder remove "Emergency medicine/CPR" --recursive
```

Export a folder and all of its subfolders:

```bash
wiki export --folder "Emergency medicine" --format md --out emergency.md
wiki export --folder "Emergency medicine" --format html
wiki export --folder "Emergency medicine" --format epub --out emergency.epub
```

Opening `/collections` redirects to the unified `/bookmarks` page. Existing
flat bookmark folders and collections are migrated automatically on first open,
and a timestamped database backup is written before the migration.

### Export and print

```bash
wiki export "Black hole" --format html --out black-hole.html
wiki export "Black hole" --format md
wiki print "Black hole"
```

The print command writes a print-optimized HTML file and opens the default
browser. Use the browser's print dialog for PDF or paper output.

### Bookmarks and history

```bash
wiki bookmark add "Black hole"
wiki bookmark add "Sepsis" --folder "Emergency medicine" --note "Check antibiotics"
wiki bookmark add "CPR" --folder "Emergency medicine/CPR"
wiki bookmark list --tree
wiki bookmark move "CPR" --from "Emergency medicine/CPR" --folder "Emergency medicine"
wiki bookmark remove "Black hole"
wiki bookmark remove "Sepsis" --folder "Emergency medicine"
wiki history
```

The TUI has the same tree. Press `Ctrl+B` to open it, `Enter` to open or
expand, `J`/`K` to reorder, `>`/`<` to indent/outdent, `n` to create a folder
and `d` to delete the selected folder or bookmark.

The web reader restores your previous scroll position, shows citation previews,
and lists related articles based on shared links.

### Kiwix ZIM

```bash
wiki zim list
wiki zim download top100
wiki zim import wikipedia_en_100_full_2026-11.zim
wiki zim download best --dest /tmp/zim
```

The importer supports current ZIM v6 archives with zstd, xz, bzip2 or zlib
clusters and both old and new namespace schemes. It extracts text HTML only; media
is ignored in text-only editions.

### Library management

```bash
wiki backup --out backup.db
wiki restore backup.db
wiki pack --out emergency-wikipedia.zip
wiki unpack emergency-wikipedia.zip
wiki editions list
wiki editions use medical
wiki editions remove old
wiki prune
wiki vacuum
```

`pack` creates a portable zip containing a consistent database snapshot and a
manifest. Restore/unpack commands refuse to overwrite an existing database
unless `--force` is passed.

### Rebuild the search index

```bash
wiki reindex
```

Use this after upgrading from a version that indexed table and infobox cells in
the search body. It rebuilds searchable prose from stored HTML without
downloading anything.

### Health and statistics

```bash
wiki stats
wiki doctor
wiki doctor --fix-links
```

## Storage

By default, data lives in:

```text
$XDG_DATA_HOME/emergency-wikipedia/
```

or `~/.local/share/emergency-wikipedia/` when `XDG_DATA_HOME` is unset. Set
`EW_DATA_DIR` or pass `--db` to use another location.

An edition is one SQLite database containing article text/HTML, the FTS5 index,
the link graph, bookmarks, history and ingestion state. Stored article HTML is
zstd-compressed. A 10,000-article text-only library is typically around 1–3 GB.

## Architecture

```text
Wikimedia pageview + parse API ─┐
                                ├─> normalization ─> SQLite + FTS5
Kiwix ZIM download + reader ────┘                         │
                                                          ├─ CLI
                                                          ├─ Bubble Tea TUI
                                                          └─ net/http + HTMX web UI
```

Key packages:

- `internal/wikiapi` — pageview ranking, title resolution and parsed article HTML.
- `internal/render` — HTML cleanup, link rewriting, text/TOC extraction.
- `internal/ingest` — resumable API downloads and on-demand fetches.
- `internal/zim` — ZIM download, reader and importer.
- `internal/store` — SQLite schema, FTS and link graph.
- `internal/library` — shared reading/search/export service.
- `internal/web` — server-rendered HTMX UI.
- `internal/tui` — Bubble Tea terminal UI.

## Development

```bash
make test
make vet
make build
make verify-version
```

Versioning is documented in [CONTRIBUTING.md](CONTRIBUTING.md). The `VERSION`
file is the single source of truth and is injected into the binary at build
time.

The tests use httptest and temporary SQLite databases; they do not require
network access. The ZIM importer was validated against a current Kiwix Wikipedia
archive.

## Licensing

The tool is MIT licensed.

Wikipedia article text is available under the
[Creative Commons Attribution-ShareAlike 4.0 License](https://creativecommons.org/licenses/by-sa/4.0/).
Every article page and export includes a source link and revision attribution.
Pageview ranking data is published by the Wikimedia Foundation under CC0.

This project is not affiliated with the Wikimedia Foundation or Kiwix.
