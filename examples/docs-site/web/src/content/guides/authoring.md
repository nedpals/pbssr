# Authoring docs

Every page lives as a Markdown file under `web/src/content/` and is registered in `web/src/content/docs.json`. Keeping one manifest eliminates drift between navigation menus and prerendered routes.

## Manifest entry format

```json title="web/src/content/docs.json"
{
  "route": "/guides/authoring/",
  "title": "Authoring docs",
  "section": "Guides",
  "file": "guides/authoring.md",
  "summary": "Add pages in one manifest so navigation and routes stay in sync."
}
```

Each `route` must start and end with `/`, stay unique, and avoid dot segments or double slashes. `prerender.Export` enforces route validity during export, while the frontend loader in `web/src/lib/docs.ts` verifies slash delimiters and compiled Markdown presence.

## Supported Markdown

The build-time Vite plugin in `web/docs-plugin.mjs` compiles Markdown using `unified`, `remark-parse`, `remark-gfm`, `remark-rehype`, `rehype-slug`, and `rehype-highlight` into structured document nodes rendered safely as React elements without `dangerouslySetInnerHTML`:

- Headings (`#`, `##`, `###`) with deterministic slug IDs and clickable `#` anchor links
- Paragraphs with inline `` `code` ``, `**bold**`, `*italic*`, and `[links](/getting-started/)`
- Fenced code blocks (`go`, `sh`, `json`, or plain text) with optional `title="..."`
- Bullet lists, numbered lists, blockquotes (`Note:` / `Tip:` callouts), GFM tables, and horizontal rules

## Fenced Go highlighting

Fenced code blocks are highlighted at build time by `rehype-highlight`, while the original unhighlighted source is preserved for the copy button:

```go title="example.go"
// FormatGreeting builds a plain welcome message.
func FormatGreeting(name string) string {
	if name == "" {
		return "hello, pbssr"
	}
	return "hello, " + name
}
```

Every internal link uses a regular `<a href>` element prefixed with the configured base path, so navigation works reliably with or without client JavaScript.

Return to [Overview](/) or inspect [Static export](/guides/static-export/).
