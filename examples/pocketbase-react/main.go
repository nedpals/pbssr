// The pocketbase-react starter hosts a React 19 + Vite SSR frontend inside PocketBase.
package main

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

//go:embed all:web/dist
var distFS embed.FS

type seedPost struct {
	Slug    string
	Title   string
	Summary string
	Body    string
}

var seedPosts = []seedPost{
	{
		Slug:    "one-binary-pocketbase",
		Title:   "One binary, one deploy",
		Summary: "Embed the React build and ship a single CGO-free executable.",
		Body: "PocketBase already serves the API, admin dashboard, and SQLite data file. This starter " +
			"adds a Goja-rendered React frontend to the same process so a deploy is one file plus its " +
			"data directory.\n\nRun make build to typecheck the Vite app, verify the bundle in Goja, " +
			"and compile the binary with web/dist embedded.",
	},
	{
		Slug:    "goja-rendered-react",
		Title:   "Server-rendered React in Goja",
		Summary: "Render React 19 HTML inside the Go process without a Node runtime.",
		Body: "The SSR entry fetches published posts from /api/collections/posts/records through " +
			"PocketBase's own router. No superuser client or TCP loopback hop is involved.\n\nEach " +
			"request returns complete HTML with record-specific titles and Open Graph tags, then React " +
			"hydrates the same markup in the browser.",
	},
	{
		Slug:    "cache-and-invalidate",
		Title:   "Cache pages and invalidate on change",
		Summary: "Serve cached SSR pages that refresh when PocketBase records change.",
		Body: "Public routes are cached by pbssr with an explicit route allowlist. PocketBase record " +
			"hooks purge that cache after successful post creates, updates, and deletes.\n\nEdit a post " +
			"in the PocketBase dashboard and reload the page to see the fresh server-rendered HTML.",
	},
}

func productionDist(embedded fs.FS) (fs.FS, error) {
	const manifest = "web/dist/server/ssr/pbssr-manifest.json"
	if _, err := fs.Stat(embedded, manifest); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("embedded web/dist is missing server/ssr/pbssr-manifest.json: run `cd web && pnpm run build` (or `make build`) before building the binary, or start with --dev to use on-disk files")
		}
		return nil, fmt.Errorf("inspect embedded web/dist: %w", err)
	}
	sub, err := fs.Sub(embedded, "web/dist")
	if err != nil {
		return nil, fmt.Errorf("embedded web/dist: %w", err)
	}
	return sub, nil
}

func ensurePostsCollection(app core.App) error {
	collection, err := app.FindCollectionByNameOrId("posts")
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find posts collection: %w", err)
		}
		collection = core.NewBaseCollection("posts")
		publicRule := "published = true"
		collection.ListRule = types.Pointer(publicRule)
		collection.ViewRule = types.Pointer(publicRule)
		collection.Fields.Add(
			&core.TextField{Name: "slug", Required: true},
			&core.TextField{Name: "title", Required: true},
			&core.TextField{Name: "summary", Required: true},
			&core.TextField{Name: "body", Required: true},
			&core.BoolField{Name: "published"},
		)
		collection.AddIndex("idx_posts_slug", true, "slug", "")
		if err := app.Save(collection); err != nil {
			return fmt.Errorf("save posts collection: %w", err)
		}
	}

	for _, post := range seedPosts {
		if _, err := app.FindFirstRecordByData(collection, "slug", post.Slug); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find seed post %q: %w", post.Slug, err)
		}
		record := core.NewRecord(collection)
		record.Set("slug", post.Slug)
		record.Set("title", post.Title)
		record.Set("summary", post.Summary)
		record.Set("body", post.Body)
		record.Set("published", true)
		if err := app.Save(record); err != nil {
			return fmt.Errorf("save seed post %q: %w", post.Slug, err)
		}
	}
	return nil
}

func registerStarter(app core.App, embedded fs.FS, onReady func(*pbadapter.Site)) error {
	allowFetch, err := fetch.AllowRoutes("GET /api/collections/posts/records")
	if err != nil {
		return err
	}
	allowCache, err := pbssr.AllowCacheRoutes("/", "/posts/{slug}")
	if err != nil {
		return err
	}

	siteConfig := pbadapter.SiteConfig{
		AllowMissingBuild: app.IsDev(),
		Cache: &pbssr.CacheConfig{
			Allow: allowCache,
			TTL:   30 * time.Second,
		},
		InvalidateCollections: []string{"posts"},
		Renderer: pbssr.Config{
			Fetch: fetch.Config{
				AllowFetch:    allowFetch,
				MaxFetchCount: 4,
			},
		},
		OnReady: onReady,
	}
	if app.IsDev() {
		siteConfig.PublicDir = "web/dist"
	} else {
		sub, err := productionDist(embedded)
		if err != nil {
			return err
		}
		siteConfig.PublicFS = sub
	}

	app.OnServe().BindFunc(func(event *core.ServeEvent) error {
		if err := ensurePostsCollection(app); err != nil {
			return err
		}
		return event.Next()
	})
	pbadapter.RegisterSite(app, siteConfig)
	return nil
}

func main() {
	app := pocketbase.New()
	app.OnBootstrap().BindFunc(func(event *core.BootstrapEvent) error {
		if err := event.Next(); err != nil {
			return err
		}
		return registerStarter(app, distFS, nil)
	})
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}
