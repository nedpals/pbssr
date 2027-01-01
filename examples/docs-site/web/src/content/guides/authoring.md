# Authoring docs

Every page lives as a Markdown file under `web/src/content/` and appears in `web/src/content/docs.json`. Keeping one manifest keeps sidebar navigation and prerendered routes in sync.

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

`web/docs-plugin.mjs` compiles Markdown at build time in Node into structured document nodes that React renders as elements, with raw HTML disabled:

- Headings (`#`, `##`, `###`) with slug IDs and `#` anchor links
- Paragraphs with inline `` `code` ``, `**bold**`, `*italic*`, and `[links](/getting-started/)`
- Fenced code blocks (`go`, `sh`, `json`, `text`, or other highlighted languages) with optional `title="..."`
- Bullet lists, numbered lists, blockquotes (`Note:` / `Tip:` callouts), GFM tables, and horizontal rules

## Fenced Go highlighting

`rehype-highlight` highlights fenced code at build time while keeping the original source for the copy button:

```go title="example.go"
// FormatGreeting builds a plain welcome message.
func FormatGreeting(name string) string {
	if name == "" {
		return "hello, pbssr"
	}
	return "hello, " + name
}
```

Every internal link uses a regular `<a href>` prefixed with the configured base path, so navigation works with or without client JavaScript.

Return to [Overview](/) or inspect [Static export](/guides/static-export/).
