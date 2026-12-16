# Documentation and contribution rules

## Audience and placement

- **`guides/`**: Consumer documentation organized by reader journey and topic (`getting-started.md`, `hosting/`, `frontend/`, `testing/`, `runtime/`, `deployment.md`, `security.md`, `compatibility.md`, `alternatives.md`).
- **`reports/`**: Maintainer procedures, release checklists, architecture notes, performance profiles, and dated verification evidence.
- **GoDoc**: Authoritative contract for exported Go signatures, struct fields, defaults, sentinels, ownership, concurrency, and cancellation. Link to GoDoc from `guides/` rather than duplicating field catalogs.
- **`README.md`**: SSR-first entry point (with the playful full name preserved), vanilla starter, fit/limits, author origin, short comparison FAQ, and canonical `https://github.com/nedpals/pbssr/blob/main/...` links so both GitHub and npm render every link cleanly. Place runtime-only and email APIs after the SSR path.

## Editing standards

- Write plain, concrete prose for the stated reader. Label implementation status honestly (implemented vs proposed vs experimental).
- Write consumer docs for a standalone `pbssr` repository: run commands from the repository root and use canonical `github.com/nedpals/pbssr` import paths. Omit sibling-checkout paths and avoid implying unpublished releases exist.
- Link to the single authoritative page or GoDoc symbol instead of duplicating contracts across files.
- Keep claims grounded in repository evidence. First-party project use (RouteTwelve, webDavao) is not third-party endorsement; keep competitor research outside tracked repository files.
- Update [reports/maintenance/documentation-map.md](reports/maintenance/documentation-map.md) whenever guide paths move or consolidate.

## Validation

- Run `git diff --check` and verify moved local links and heading anchors after documentation edits.
- For GoDoc edits, run `gofmt`, inspect rendered output with `go doc`, and run affected module tests when examples or behavior need verification.
- Keep executable behavior unchanged during documentation-only tasks. Report confirmed implementation bugs with reproduction steps rather than altering behavior silently in a docs patch.
