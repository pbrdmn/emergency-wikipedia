# Contributing

## Development

Requirements: Go 1.26+.

```bash
make build
make test
make vet
make install
```

## Versioning

The source of truth is the `VERSION` file. The build injects it into
`internal/version.Version` through `-ldflags`.

Every user-facing change must include a version bump and a `CHANGELOG.md` entry.

Follow SemVer:

- **MAJOR** — breaking CLI, configuration, database or on-disk format changes.
- **MINOR** — new commands, flags, UI capabilities or backward-compatible schema
  changes.
- **PATCH** — bug fixes, help text, documentation and performance improvements.

While the project is pre-1.0, breaking changes bump the minor version and must be
called out in the changelog.

Bump with:

```bash
make bump-patch   # 0.2.0 -> 0.2.1
make bump-minor   # 0.2.1 -> 0.3.0
make bump-major   # 0.3.0 -> 1.0.0
```

Then add a changelog entry, run:

```bash
make test
make verify-version
```

Commit, tag, and push:

```bash
git add -A
git commit -m "Release vX.Y.Z"
git tag vX.Y.Z
git push origin main --tags
```

## Commit conventions

Prefer Conventional Commits:

- `feat:` — new behavior, normally a minor bump.
- `fix:` — bug fix, normally a patch bump.
- `docs:` / `chore:` — documentation or maintenance, normally a patch bump.
- `feat!:` or `BREAKING CHANGE:` — breaking change, major bump.

## Code layout

- `internal/wikiapi` — Wikimedia rankings and article API.
- `internal/ingest` — download and fetch pipeline.
- `internal/render` — HTML cleanup, link rewriting and text extraction.
- `internal/store` — SQLite schema, FTS and link graph.
- `internal/library` — shared reading/search/export service.
- `internal/web` — web UI and templates.
- `internal/tui` — terminal UI.
- `internal/zim` — Kiwix download, reader and import.
