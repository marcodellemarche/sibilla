import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath } from 'node:url'

const src = fileURLToPath(new URL('./src', import.meta.url))

// The copied Platform Kit and shadcn/ui files keep their upstream import paths,
// so the aliases below point those at our folders instead of rewriting them.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: [
      {
        find: /^@\/registry\/default\/components\/ui\//,
        replacement: `${src}/components/ui/`,
      },
      {
        find: /^@\/registry\/default\/platform\/platform-kit-nextjs\//,
        replacement: `${src}/platform-kit/`,
      },
      { find: /^@\//, replacement: `${src}/` },
    ],
  },
  define: {
    // The copied SQL editor reads these Next.js build-time flags. Both are off:
    // the spike does not copy the AI route and runs no chat.
    'process.env.NEXT_PUBLIC_ENABLE_AI_QUERIES': '"false"',
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsInlineLimit: 0,
    sourcemap: false,
    chunkSizeWarningLimit: 2048,
  },
})
