package pocketbase_test

import (
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/pocketbase"
	pb "github.com/pocketbase/pocketbase"
)

func ExampleRegisterSite() {
	allow, err := pbssr.AllowCacheRoutes("/events/{slug}")
	if err != nil {
		panic(err)
	}
	app := pb.New()
	pocketbase.RegisterSite(app, pocketbase.SiteConfig{
		Cache: &pbssr.CacheConfig{Allow: allow},
	})
}
