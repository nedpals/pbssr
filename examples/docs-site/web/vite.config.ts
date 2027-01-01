import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from '@nedpals/pbssr/vite';
import { docsMarkdownPlugin } from './docs-plugin.mjs';

function normalizeBase(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed || trimmed === '/') return '/';
  const withLead = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
  return withLead.endsWith('/') ? withLead : `${withLead}/`;
}

const base = normalizeBase(process.env.PBSSR_BASE_PATH ?? '/pbssr/');

export default defineConfig({
  base,
  define: {
    __PBSSR_BASE_PATH__: JSON.stringify(base),
  },
  plugins: [docsMarkdownPlugin(), react(), pbssr()],
});
