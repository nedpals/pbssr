#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

echo "==> Building pbssr"
(
  cd "$pbssr_root"
  pnpm run build
)

echo "==> Packing pbssr tarball"
tarball_name="$(cd "$pbssr_root/js" && npm pack --pack-destination "$tmp_dir" --silent | tail -n 1)"
tarball="$tmp_dir/$tarball_name"
if [[ ! -f "$tarball" ]]; then
  echo "ERROR: expected tarball at $tarball" >&2
  exit 1
fi

echo "==> Verifying tarball contents"
tar_list="$tmp_dir/tar-contents.txt"
tar -tzf "$tarball" > "$tar_list"

for required in \
  "package/package.json" \
  "package/README.md" \
  "package/LICENSE" \
  "package/dist/server.js" \
  "package/dist/server.d.ts" \
  "package/dist/client.js" \
  "package/dist/client.d.ts" \
  "package/dist/react.js" \
  "package/dist/react.d.ts" \
  "package/dist/react-server.js" \
  "package/dist/react-server.d.ts" \
  "package/dist/vite.js" \
  "package/dist/vite.d.ts" \
  "package/dist/vite-config.js" \
  "package/dist/vite-build.js" \
  "package/dist/vite-dev.js" \
  "package/dist/email.js" \
  "package/dist/email.d.ts" \
  "package/dist/node-stream-stub.js" \
  "package/dist/node-stream-stub.d.ts"
do
  if ! grep -Fxq "$required" "$tar_list"; then
    echo "ERROR: missing required file in tarball: $required" >&2
    exit 1
  fi
done

if grep -E '(\.go$|^package/test/|^package/js/|^package/src/)' "$tar_list"; then
  echo "ERROR: unexpected Go or source/test files leaked into tarball" >&2
  exit 1
fi

if tar -xOzf "$tarball" package/package.json | grep -q '"dependencies"'; then
  echo "ERROR: npm package must not declare production runtime dependencies" >&2
  exit 1
fi

if ! cmp -s "$pbssr_root/js/README.md" <(tar -xOzf "$tarball" package/README.md); then
  echo "ERROR: npm tarball README differs from js/README.md" >&2
  exit 1
fi
if ! cmp -s "$pbssr_root/LICENSE" <(tar -xOzf "$tarball" package/LICENSE); then
  echo "ERROR: npm tarball license differs from the repository license" >&2
  exit 1
fi

echo "==> Creating temporary external consumer project"
consumer="$tmp_dir/consumer"
mkdir -p "$consumer/src"

cat > "$consumer/package.json" << 'EOF'
{
  "name": "pbssr-pack-consumer",
  "private": true,
  "type": "module"
}
EOF

cat > "$consumer/tsconfig.json" << 'EOF'
{
  "compilerOptions": {
    "target": "ES2020",
    "module": "NodeNext",
    "moduleResolution": "NodeNext",
    "jsx": "react-jsx",
    "strict": true,
    "noEmit": true,
    "skipLibCheck": true
  },
  "include": ["src", "vite.config.ts"]
}
EOF

cat > "$consumer/vite.config.ts" << 'EOF'
import { defineConfig } from 'vite';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [pbssr()],
});
EOF

cat > "$consumer/index.html" << 'EOF'
<!doctype html>
<html>
  <head><title>Pack Check</title></head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/main.tsx"></script>
  </body>
</html>
EOF

cat > "$consumer/src/entry-server.tsx" << 'EOF'
import { createRequestHandler } from '@nedpals/pbssr/server';
import { renderReactPage } from '@nedpals/pbssr/react-server';

export default createRequestHandler(() => renderReactPage(<main>hello from pack</main>));
EOF

cat > "$consumer/src/main.tsx" << 'EOF'
import { mountReact } from '@nedpals/pbssr/react';
import { mountDocument } from '@nedpals/pbssr/client';

export const keepClientImport = mountDocument;
void mountReact((bootstrap: { ok?: boolean } | undefined) => (
  <main>{bootstrap?.ok ? 'hydrated' : 'client'}</main>
));
EOF

echo "==> Installing tarball into consumer project with pinned build dependencies"
(
  cd "$consumer"
  # Keep the external fixture pinned to the versions resolved by pnpm-lock.yaml.
  npm install --no-audit --no-fund --save-exact "$tarball" \
    vite@6.4.6 \
    react@19.3.1 \
    react-dom@19.3.1 \
    typescript@5.9.3 \
    @types/react@19.3.3 \
    @types/react-dom@19.3.0
)

echo "==> Typechecking consumer project (core subpaths without TanStack peers)"
(
  cd "$consumer"
  ./node_modules/.bin/tsc --noEmit
)

echo "==> Building consumer Vite app with pbssr()"
(
  cd "$consumer"
  ./node_modules/.bin/vite build
)

echo "==> Verifying canonical per-target layout"
test -f "$consumer/dist/server/ssr/entry-server.cjs"
test -f "$consumer/dist/server/ssr/pbssr-manifest.json"
test ! -e "$consumer/dist/server/pbssr-manifest.json"

echo "==> Executing built output in Goja via pbssr-check"
(
  cd "$pbssr_root"
  go run ./cmd/pbssr-check -dir "$consumer/dist" -target ssr
)

echo "==> Compiling and testing pinned email delivery examples offline"
core_deps="$(
  cd "$pbssr_root"
  go list -deps . ./email/emailtest ./pbssrtest
)"
if grep -Eq 'github\.com/(wneessen/go-mail|resend/resend-go|pocketbase/pocketbase|redis/go-redis)' <<< "$core_deps"; then
  echo "ERROR: provider mail, pocketbase, or redis SDK leaked into core pbssr or runtime testing helpers" >&2
  exit 1
fi
(
  cd "$pbssr_root/examples/email-delivery"
  go vet ./...
  go test ./...
)

echo "PASS: verify-pack.sh succeeded"
