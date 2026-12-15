package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"

	"github.com/dop251/goja_nodejs/require"
	"github.com/nedpals/playground/pbssr/examples/extensions/asyncmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/kvmod"
	"github.com/nedpals/playground/pbssr/examples/extensions/syncmod"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

//go:embed js/entry.cjs
var entryBundle []byte

type combinedResult struct {
	Tagged      string  `json:"tagged"`
	AsyncValue  string  `json:"asyncValue"`
	NativeValue *string `json:"nativeValue"`
}

func main() {
	ctx := context.Background()

	asyncStore := asyncmod.NewMemoryStore(map[string]string{
		"welcome": "hello from async Go worker",
	})
	nativeStore := kvmod.NewMemoryStore(map[string]string{
		"welcome": "hello from app:kv native import",
	})

	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("entry.cjs", entryBundle),
		Modules: []runtime.Module{
			nodejs.New(nodejs.Options{
				NativeModules: map[string]require.ModuleLoader{
					kvmod.ModuleName: kvmod.Loader(nativeStore),
				},
			}),
			syncmod.New(syncmod.Options{Prefix: "demo"}),
			asyncmod.New(asyncStore),
		},
	})
	defer func() {
		if err := rt.Shutdown(ctx); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()

	if err := rt.Validate(ctx); err != nil {
		log.Fatalf("validate bundle: %v", err)
	}

	runCtx := syncmod.WithRunTag(ctx, "cli")
	out, err := runtime.Call[combinedResult](rt, runCtx, "combined", "welcome")
	if err != nil {
		log.Fatalf("call combined: %v", err)
	}

	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		log.Fatalf("marshal result: %v", err)
	}
	fmt.Println(string(encoded))
}
