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

Each `route` must start and end with `/`, stay unique, and avoid dot segments or double slashes. Both the Go exporter and the frontend loader reject invalid entries.

## Supported Markdown

The app-local parser in `web/src/lib/markdown.ts` converts Markdown directly into React elements without `dangerouslySetInnerHTML`:

- Headings (`#`, `##`, `###`) with deterministic slug IDs and clickable `#` anchor links
- Paragraphs with inline `` `code` ``, `**bold**`, `*italic*`, and `[links](/getting-started/)`
- Fenced code blocks (`go`, `sh`, `json`, or plain text) with optional `title="..."`
- Bullet lists, numbered lists, blockquotes, pipe tables, and horizontal rules

## Fenced Go highlighting

Fenced `go` blocks pass through the lexer in `web/src/lib/highlight-go.ts`, tagging comments, raw and quoted strings, numbers, keywords, builtins, types, and function calls:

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
