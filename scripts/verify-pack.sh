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
tarball_name="$(cd "$pbssr_root" && npm pack --pack-destination "$tmp_dir" --silent | tail -n 1)"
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
  "package/dist/tanstack.js" \
  "package/dist/tanstack.d.ts" \
  "package/dist/tanstack-query.js" \
  "package/dist/tanstack-query.d.ts" \
  "package/dist/tanstack-vite.js" \
  "package/dist/tanstack-vite.d.ts" \
  "package/dist/react-assets.js" \
  "package/dist/react-assets.d.ts"
do
  if ! grep -Fxq "$required" "$tar_list"; then
    echo "ERROR: missing required file in tarball: $required" >&2
    exit 1
  fi
done

if grep -E '(\.go$|^package/js-test/|^package/js/|^package/src/)' "$tar_list"; then
  echo "ERROR: unexpected Go or source/test files leaked into tarball" >&2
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
import { pbssr } from 'pbssr/vite';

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
import { createRequestHandler } from 'pbssr/server';
import { renderReactPage } from 'pbssr/react-server';

export default createRequestHandler(() => renderReactPage(<main>hello from pack</main>));
EOF

cat > "$consumer/src/main.tsx" << 'EOF'
import { mountReact } from 'pbssr/react';
import { mountDocument } from 'pbssr/client';

export const keepClientImport = mountDocument;
void mountReact((bootstrap: { ok?: boolean } | undefined) => (
  <main>{bootstrap?.ok ? 'hydrated' : 'client'}</main>
));
EOF

echo "==> Installing tarball into consumer project"
(
  cd "$consumer"
  npm install --no-audit --no-fund "$tarball" vite react react-dom typescript @types/react @types/react-dom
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

echo "==> Executing built output in Goja via pbssr-check"
(
  cd "$pbssr_root"
  go run ./cmd/pbssr-check -dir "$consumer/dist"
)

echo "==> Installing optional TanStack peers and checking public helper types"
(
  cd "$consumer"
  npm install --no-audit --no-fund @tanstack/react-router@1.170.46 @tanstack/react-query@5.104.1 @tanstack/react-router-ssr-query@1.167.3
)
cat > "$consumer/src/tanstack.ts" << 'EOF'
import { mountTanStackRouter } from 'pbssr/tanstack';
import { setupTanStackQuerySsr } from 'pbssr/tanstack-query';
import { tanstackPbssr } from 'pbssr/tanstack-vite';
import { ViteHead, ViteScripts } from 'pbssr/react-assets';
export { mountTanStackRouter, setupTanStackQuerySsr, tanstackPbssr, ViteHead, ViteScripts };
EOF
(
  cd "$consumer"
  ./node_modules/.bin/tsc --noEmit
  node --input-type=module -e "await Promise.all(['pbssr/tanstack', 'pbssr/tanstack-query', 'pbssr/tanstack-vite', 'pbssr/react-assets'].map(specifier => import(specifier)))"
)

echo "PASS: verify-pack.sh succeeded"
