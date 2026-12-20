#!/usr/bin/env bash
set -euo pipefail

# Verify the unpublished standalone candidate through an isolated file-backed
# Go module proxy. No repository checkout, local replace directive, or workspace
# is used by the external consumer modules.
pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
repo_root="$(git -C "$pbssr_root" rev-parse --show-toplevel)"
revision="${1:-HEAD}"
version="${PBSSR_CANDIDATE_VERSION:-v0.1.0}"
tmp_dir="$(mktemp -d)"
trap 'chmod -R u+w "$tmp_dir" 2>/dev/null || true; rm -rf "$tmp_dir"' EXIT

if [[ "$pbssr_root" == "$repo_root" ]]; then
  source_prefix=""
else
  source_prefix="${pbssr_root#"$repo_root"/}"
fi

package_version="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["version"])' "$repo_root/js/package.json")"
if [[ "$package_version" != "${version#v}" ]]; then
  printf 'ERROR: package.json version %s does not match candidate %s\n' "$package_version" "$version" >&2
  exit 1
fi

mkdir -p "$tmp_dir/src"
git -C "$repo_root" archive "$revision" | tar -x -C "$tmp_dir/src"
src_root="$tmp_dir/src${source_prefix:+/$source_prefix}"

for module_file in go.mod nodejs/go.mod pocketbase/go.mod cache/redis/go.mod; do
  if grep -Eq '^[[:space:]]*replace[[:space:]]' "$src_root/$module_file"; then
    printf 'ERROR: %s contains a local replace directive\n' "$module_file" >&2
    exit 1
  fi
done

echo "==> Staging file-backed Go module proxy for $version"
mkdir -p "$tmp_dir/stage" "$tmp_dir/proxy"
cat > "$tmp_dir/stage/go.mod" <<'EOF'
module example.com/pbssr-stage-proxy

go 1.27.0

require golang.org/x/mod v0.42.0
EOF

cat > "$tmp_dir/stage/main.go" <<'EOF'
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

func main() {
	modulePath, version, srcDir, proxyDir := os.Args[1], os.Args[2], os.Args[3], os.Args[4]
	escaped, err := module.EscapePath(modulePath)
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Join(proxyDir, filepath.FromSlash(escaped), "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	info, err := json.Marshal(struct {
		Version string
		Time    string
	}{version, time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, version+".info"), append(info, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	goMod, err := os.ReadFile(filepath.Join(srcDir, "go.mod"))
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, version+".mod"), goMod, 0o644); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "list"), []byte(version+"\n"), 0o644); err != nil {
		log.Fatal(err)
	}
	archive, err := os.Create(filepath.Join(dir, version+".zip"))
	if err != nil {
		log.Fatal(err)
	}
	if err := zip.CreateFromDir(archive, module.Version{Path: modulePath, Version: version}, srcDir); err != nil {
		_ = archive.Close()
		log.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("staged %s@%s\n", modulePath, version)
}
EOF

stage_module() {
  local module_path="$1" src_dir="$2"
  (cd "$tmp_dir/stage" && GOWORK=off go run -mod=mod main.go "$module_path" "$version" "$src_dir" "$tmp_dir/proxy")
}
stage_module github.com/nedpals/pbssr "$src_root"
stage_module github.com/nedpals/pbssr/nodejs "$src_root/nodejs"
stage_module github.com/nedpals/pbssr/pocketbase "$src_root/pocketbase"
stage_module github.com/nedpals/pbssr/cache/redis "$src_root/cache/redis"

export GOWORK=off
export GOMODCACHE="$tmp_dir/modcache"
# Use the staged PBSSR modules first, then the caller's dependency proxy if set.
export GOPROXY="file://$tmp_dir/proxy,${GOPROXY:-https://proxy.golang.org,direct}"
export GONOSUMDB="github.com/nedpals/pbssr"

echo "==> Core module: clean external consumer with real Goja render"
core_dir="$tmp_dir/core-smoke"
mkdir -p "$core_dir"
(
  cd "$core_dir"
  go mod init example.com/pbssr-core-smoke >/dev/null
  go get "github.com/nedpals/pbssr@$version"
  cat > smoke_test.go <<'EOF'
package smoke

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/runtime"
)

func TestRealGojaRender(t *testing.T) {
	renderer := pbssr.New(pbssr.Config{Runtime: runtime.Config{
		Bundle: runtime.BundleBytes("entry-server.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				async fetch() {
					return new Response("<h1>goja-core-ok</h1>", {
						headers: { "content-type": "text/html; charset=utf-8" },
					});
				},
			};
		`)),
	}})
	defer renderer.Close()

	res, err := renderer.Fetch(
		httptest.NewRequest(http.MethodGet, "https://example.test/", nil),
		pbssr.FetchOptions{Origin: "https://example.test"},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "goja-core-ok") {
		t.Fatalf("unexpected render: status=%d body=%q", res.StatusCode, body)
	}
}
EOF
  CGO_ENABLED=0 go test ./...
  core_packages="$(go list -deps ./...)"
  if leaked="$(grep -E 'github.com/nedpals/pbssr/(nodejs|cache/redis|pocketbase)|github.com/(pocketbase/pocketbase|redis/go-redis|wneessen/go-mail|resend/resend-go)' <<< "$core_packages")"; then
    printf 'ERROR: optional dependency leaked into the core consumer package graph: %s\n' "$leaked" >&2
    exit 1
  fi
  core_modules="$(go list -m all)"
  if leaked="$(grep -E 'github.com/nedpals/pbssr/(nodejs|cache/redis|pocketbase)|github.com/(pocketbase/pocketbase|redis/go-redis|wneessen/go-mail|resend/resend-go)' <<< "$core_modules")"; then
    printf 'ERROR: optional dependency leaked into the core consumer module graph: %s\n' "$leaked" >&2
    exit 1
  fi
)

echo "==> Node.js adapter module: clean external consumer with real Goja execution"
nodejs_dir="$tmp_dir/nodejs-smoke"
mkdir -p "$nodejs_dir"
(
  cd "$nodejs_dir"
  go mod init example.com/pbssr-nodejs-smoke >/dev/null
  go get "github.com/nedpals/pbssr/nodejs@$version" "github.com/nedpals/pbssr@$version"
  cat > smoke_test.go <<'EOF'
package smoke

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/nodejs"
	"github.com/nedpals/pbssr/runtime"
)

func TestNodeJSBuffer(t *testing.T) {
	renderer := pbssr.New(pbssr.Config{Runtime: runtime.Config{
		Bundle: runtime.BundleBytes("entry-server.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				async fetch() {
					const buf = Buffer.from("nodejs-adapter-ok", "utf8");
					return new Response(buf.toString("utf8"));
				},
			};
		`)),
		Modules: []runtime.Module{nodejs.New(nodejs.Options{})},
	}})
	defer renderer.Close()

	res, err := renderer.Fetch(
		httptest.NewRequest(http.MethodGet, "https://example.test/", nil),
		pbssr.FetchOptions{Origin: "https://example.test"},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "nodejs-adapter-ok" {
		t.Fatalf("unexpected body: %q", body)
	}
}
EOF
  CGO_ENABLED=0 go test ./...
)

echo "==> PocketBase adapter module: clean external consumer"
pocketbase_dir="$tmp_dir/pocketbase-smoke"
mkdir -p "$pocketbase_dir"
(
  cd "$pocketbase_dir"
  go mod init example.com/pbssr-pocketbase-smoke >/dev/null
  go get "github.com/nedpals/pbssr/pocketbase@$version"
  cat > smoke_test.go <<'EOF'
package smoke

import (
	"testing"

	"github.com/nedpals/pbssr/pocketbase"
	pb "github.com/pocketbase/pocketbase"
)

func TestPocketBaseAdapterSmoke(t *testing.T) {
	app := pb.New()
	if app == nil {
		t.Fatal("expected PocketBase app")
	}
	pocketbase.RegisterSite(app, pocketbase.SiteConfig{})
}
EOF
  CGO_ENABLED=0 go test ./...
)

echo "==> Redis cache adapter module: clean external consumer against real Redis"
redis_dir="$tmp_dir/redis-smoke"
mkdir -p "$redis_dir"
(
  cd "$redis_dir"
  go mod init example.com/pbssr-redis-smoke >/dev/null
  go get "github.com/nedpals/pbssr/cache/redis@$version"
  cat > smoke_test.go <<'EOF'
package smoke

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	pbredis "github.com/nedpals/pbssr/cache/redis"
	goredis "github.com/redis/go-redis/v9"
)

func TestRedisStoreSmoke(t *testing.T) {
	bin := os.Getenv("REDIS_SERVER")
	if bin == "" {
		var err error
		bin, err = exec.LookPath("redis-server")
		if err != nil {
			t.Fatalf("redis-server not found: %v", err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cmd := exec.Command(bin,
		"--bind", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--save", "",
		"--appendonly", "no",
		"--dir", t.TempDir(),
		"--loglevel", "warning",
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("redis did not start: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	client := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	store, err := pbredis.New(pbredis.Config{Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(context.Background(), "ns", "scope", "key"); err != nil {
		t.Fatalf("Get: %v", err)
	}
}
EOF
  CGO_ENABLED=0 go test ./...
)

echo "PASS: verify-standalone.sh succeeded"
