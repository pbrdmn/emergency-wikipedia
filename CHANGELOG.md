# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/).

## [0.16.0] - 2026-12-02

### Added

- One hierarchical bookmark tree with arbitrarily nested folders, manual
  ordering, and multiple folder placements per article.
- Bookmark tree web UI with create, rename, move, reorder, delete, search and
  folder export.
- `wiki folder` commands and `wiki bookmark move` for folder-path management.
- TUI bookmark tree with expand/collapse, reordering and indent/outdent.
- `folder:NAME` search filter, including subfolders; `collection:NAME` remains a
  temporary alias.

### Changed

- Replaced the separate bookmarks and collections models with
  `bookmark_folders` and `bookmark_entries`.
- `/collections` now redirects to `/bookmarks`.
- Collection export is now folder export (`wiki export --folder`).

### Migration

- Existing bookmarks, flat bookmark folders and collections migrate
  automatically into the bookmark tree on first open.
- A timestamped database backup is created before the migration runs.

## [0.15.1] - 2026-12-01

### Removed

- Emergency-specific print buttons, printable cards route, card template and
  related print styling.
- Emergency topics now behave as ordinary article links.

## [0.15.0] - 2026-12-01

### Added

- Emergency page button to fetch/update all curated emergency topics.
- Generic background title-list jobs, including full refresh behavior.
- Tests for the emergency fetch action.

## [0.14.0] - 2026-12-01

### Added

- Web collection management: list, add, remove, delete and export.
- EPUB collection export and printable emergency cards.
- Runtime PWA caching for visited articles/images and bookmark precaching.
- Image author and license attribution from Wikimedia Commons.
- TUI in-article search with `Ctrl+F`.
- Saved searches with `wiki saved add/list/remove`.

### Changed

- Collection pages expose Markdown, HTML and EPUB exports.

## [0.13.0] - 2026-12-01

### Added

- Reading-position persistence and citation popovers in the web reader.
- Related-article suggestions based on shared links.
- Bookmark folders and notes.
- Emergency reference page with disclaimer and printable layout.
- Serialized background fetch jobs and `wiki serve --resume-jobs`.
- Collection-aware search and typo-tolerant title fallback.
- GitHub Actions CI, Goreleaser configuration and distroless Dockerfile.

### Changed

- Search filters now support `collection:NAME`.

## [0.12.0] - 2026-12-01

### Added

- Library backup, restore, portable pack/unpack, edition switching/removal,
  prune and vacuum commands.
- Search filters: `title:`, `bookmarked:true`, `recent:7d`.
- Local search history shown on web and TUI home screens.
- Token authentication for web access beyond localhost.
- PWA manifest and service worker.
- JSON `/api/stats` endpoint.

### Changed

- Commands now use the explicitly selected edition when one is set.

## [0.11.1] - 2026-12-01

### Fixed

- Schema migrations now add missing `articles.image*` columns for databases
  created before image attribution support, regardless of the recorded schema
  version.
- Added a regression test that drops `image_source`, reopens the database, and
  verifies the column is restored.

## [0.11.0] - 2026-12-01

### Added

- Incremental `wiki update` command that fetches only changed article revisions.
- Curated `--preset emergency|medical|survival` editions.
- Lead image source attribution in the web UI.
- TUI section outline with `t` and Enter-to-jump.
- Web citation target highlighting.
- Named reading collections with add/list/show/remove.
- Collection export as Markdown, plain text or HTML.
- Tests for revisions, presets, collections and collection exports.

## [0.10.2] - 2026-12-01

### Fixed

- Lead images now use `max-width: 100%` with auto height instead of being
  upscaled to full width, preventing blurry rendering.

## [0.10.1] - 2026-12-01

### Fixed

- Increased SQLite busy timeout to 30 seconds and set WAL/synchronous pragmas
  once per connection pool instead of on every connection.
- Serialized in-process write operations to reduce self-contention.
- Added SQLITE_BUSY/LOCKED retry with backoff for article upserts and link
  resolution.
- Background fetch jobs retry transient database-lock failures up to three times
  before counting an article as failed.
- Added regression tests for busy retries and job-level retry behavior.

## [0.10.0] - 2026-12-01

### Added

- `×` delete action for jobs on `/jobs`.
- Resume action for interrupted/failed/canceled jobs.
- Active job cancellation when deleting a running job.
- Stale-job detection using `updated_at`; stale workers are marked interrupted.
- Rate/ETA and last-update time on the jobs pages.
- Tests for job deletion, timing/staleness, CSRF-protected actions and resume.

### Changed

- Jobs are not automatically resumed after a service restart; use Resume
  explicitly.

## [0.9.0] - 2026-12-01

### Added

- TUI inline link-navigation mode on `l`.
- Links are numbered and bolded in the article; the selected link is marked with
  `▶`.
- `j/k` or arrow keys step through links while preserving page context.
- `Enter` opens the selected link; missing links explain how to use the list.
- `L` retains the existing searchable/filterable link picker.
- Tests for inline link markers and TUI link-mode navigation.

## [0.8.0] - 2026-12-01

### Added

- Web footer now shows running/queued job count and links to `/jobs`.
- New `/jobs` page lists running and recent background jobs with source article,
  status, progress and failure count.
- `!W` brand mark.

### Changed

- Job pages are discoverable directly from every web page footer.

## [0.7.3] - 2026-12-01

### Added

- CSRF tokens for web fetch and fetch-links forms.
- `X-CSRF-Token` support for programmatic clients.
- Valid CSRF requests are accepted even when a sandboxed page sends
  `Origin: null`.

### Fixed

- Web fetch forms no longer depend on `Origin`/`Sec-Fetch-Site` headers that
  browsers or sandboxed wrappers report inconsistently.
- Missing/invalid CSRF requests are rejected and logged with origin/host/site
  details.
- Added tests for null-origin CSRF fetches, missing/invalid tokens, form tokens,
  and loopback origin handling.

## [0.7.2] - 2026-12-01

### Fixed

- Fetched articles now replace the missing-page history entry with
  `location.replace`, so browser Back does not return to the missing page.
- HTMX fetch completion uses `X-Wiki-Replace` instead of pushing via redirect.
- Loopback origin aliases are accepted even when `Sec-Fetch-Site` reports
  `cross-site` because the browser treats localhost and 127.0.0.1 as different
  sites.
- Added regression tests for loopback cross-site fetches and history replacement.

## [0.7.1] - 2026-12-01

### Fixed

- Reference lists are preserved during HTML cleaning, restoring `#cite_note-*`
  footnote targets and `#cite_ref-*` backlinks.
- Theme toggle now applies the complete light-theme variable set and updates its
  icon/aria-label.
- Local web fetches now accept localhost/127.0.0.1 origin aliases instead of
  rejecting them as cross-origin.
- Cross-origin rejections are logged with the origin, host and fetch-site values.
- Added regression tests for references, loopback origins, and theme behavior.

## [0.7.0] - 2026-12-01

### Added

- Background fetch-all-missing-links jobs.
- TUI link-picker `a` starts a background job for every missing linked article.
- Web article pages show a **Fetch missing links (N)** button.
- Web job page with HTMX-polled progress bar and completion/error state.
- Persistent `jobs` table with total/done/failed progress.
- Job start/completion logging.
- Link resolution and backlink refresh after a job finishes.
- Tests for job execution, link resolution, TUI job start, and web job pages.

### Changed

- The ingester exposes a no-resolve fetch path used by bulk jobs, avoiding a
  full link-table rebuild after every article.

## [0.6.0] - 2026-12-01

### Added

- Web missing-page fetch button now shows a loading indicator and disables itself
  while fetching.
- HTMX fetch redirects have a JavaScript fallback.
- Fetch start/success/failure logging on the server.
- `wiki serve --log-requests` request logging.
- Fetch timeout and request-detached execution so refreshing the page does not
  abort an in-flight fetch.
- `wiki fetch` interactive choice `0` caches all displayed search results.
- `wiki fetch --all` non-interactive fetch-all mode.
- Fetch-all progress, skip-cached behavior, failure summary and first-article
  display.

### Fixed

- Web fetch success now reliably opens the cached article.
- Fetch errors are shown inline instead of leaving the page unchanged.

## [0.5.0] - 2026-11-30

### Added

- A **Fetch and open** button on the web missing-article page.
- The web server now receives the same on-demand fetcher used by the CLI/TUI.
- Fetch requests are deduplicated with single-flight protection.
- Same-origin validation for web fetch requests.
- HTMX redirects and inline fetch error messages.

### Changed

- The web server's constructor and runner now accept a fetch callback.
- `wiki serve` wires online fetching automatically.

## [0.4.0] - 2026-11-30

### Added

- Link picker now shows only links available offline by default.
- `m` toggles missing links; internal links are listed first.
- `/` filters links by title or anchor text.
- `f` fetches a selected missing article from Wikipedia, caches it, and opens it.
- Link rows show anchor text when it differs from the target title.
- `space` pages down; `shift+space` and `B` page up in articles.
- Tests for link filtering, missing-link toggling, and paging.

### Changed

- Link picker header shows available/missing counts and the current view mode.
- TUI now receives an on-demand fetcher from the CLI.

## [0.3.5] - 2026-11-30

### Added

- `s` jumps to the search screen from any non-input screen.
- Search hints now advertise the shortcut.

### Fixed

- Article return target is stored separately from overlay return state, so using
  links or help no longer makes `q`/`h`/`Esc` return to the current article.
- Returning from an article opened from search results reliably shows the
  result list.
- Added tests for search shortcuts and article return behavior after overlays.

## [0.3.4] - 2026-11-30

### Fixed

- Articles opened from search results now remember the results screen, so
  `q`, `h` or `Esc` returns to the search page instead of home or the current
  article.
- Bookmark/history and random-article navigation now record their previous
  screen correctly.
- Added tests for previous-screen tracking.

## [0.3.3] - 2026-11-30

### Fixed

- `Ctrl+Q` now quits from every screen and works while the search field is
  focused.
- `Esc` twice quits from the home screen.
- `q` quits from home when the search field is unfocused.
- Search results `q` returns home with the search field unfocused.
- Article/list/link `q`, `h` and `Esc` consistently go back.
- Footer and help now show the quit/back bindings.

## [0.3.2] - 2026-11-30

### Fixed

- Search snippets are normalized to a single line, so results no longer expand
  into multiline blocks and push the TUI header off-screen.
- Infobox and table cells are excluded from searchable prose.
- Long snippets are truncated to a bounded length.
- The TUI uses the actual terminal size at startup and clamps the rendered frame
  to the detected height.

### Added

- `wiki reindex` rebuilds searchable prose and the FTS index from stored HTML
  without downloading anything.
- Tests for multiline snippets, table-text exclusion, reindexing, and height
  clamping.

## [0.3.1] - 2026-11-30

### Fixed

- Search results, bookmarks, history and the link picker now size themselves
  from the actual terminal height and scroll within their available space.
- Long titles and snippets are truncated instead of wrapping and overflowing the
  viewport.
- Added scroll indicators showing how many items remain above or below.

## [0.3.0] - 2026-11-30

### Added

- A dedicated terminal article renderer with readable paragraphs, headings,
  quick-facts infoboxes, ordinary table rows, clean link labels and missing-link
  markers.
- Vim-style navigation in the TUI: `j/k` for movement, `h` to go back, `l` or
  `Enter` to open, and `L` for the link picker.
- An article back-stack so following internal links and pressing `h` returns to
  the previous article and scroll position.
- Link picker support for both available and missing links.
- Lead image support:
  - images are captured during API downloads and on-demand fetches
  - displayed in the web UI
  - rendered as truecolor half-blocks in the TUI, with `i` to toggle
  - `wiki enrich` adds lead images to existing libraries
  - `--media lead|none` controls ingestion
- `wiki doctor --fix-links` repairs link targets and edition counts after an
  interrupted download.

### Changed

- Article search results now focus the result list after a search; press `/` to
  return to the query field.
- Link resolution falls back to article titles at read time, so an incomplete
  bulk resolution phase no longer hides links.

### Fixed

- TUI no longer shows raw `/wiki` and `/missing` URLs.
- Infobox tables no longer render as broken pipe tables.
- Missing spaces between inline links and surrounding text were fixed.
- Interrupted builds can be repaired without rebuilding every article.

## [0.2.0] - 2026-11-30

### Added

- Phased progress reporting for downloads: pageview ranking, title resolution,
  article fetching, link indexing and search optimization.
- Rate and ETA display, cached-article counts, and resumable-download reporting.
- `--progress auto|plain|none` for `wiki download`.
- `wiki fetch` help and examples for online search/cache behavior.
- `make install`, version verification, and SemVer bump targets.
- Version display in the web footer and About page.

### Changed

- Root help now includes common workflows and points to `wiki download --help`.
- Download help now documents phases, expected time/storage, resumability and
  all supported flags.
- Article title resolution only processes the candidate subset needed for the
  requested `--top`, avoiding unnecessary API calls.
- The unused `--verbose` flag was removed.

### Fixed

- Resuming a completed or interrupted download now skips cached articles.
- Version injection now has a single source of truth in the `VERSION` file.

## [0.1.0] - 2026-11-30

### Added

- Initial offline Wikipedia reader.
- Wikimedia pageview ranking and article ingestion.
- SQLite FTS5 search and internal link graph.
- Terminal UI and HTMX web UI.
- Bookmarks, history, copy, export and print views.
- Kiwix ZIM download and import support.
