import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { gzipSync } from 'node:zlib'
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'

/**
 * gzippedCopies writes a `.gz` next to every file, which the server serves as it
 * is, and puts the placeholder back: a clean checkout embeds that file so the Go
 * binary compiles without Node, and the build empties the folder it lives in.
 */
function gzippedCopies(): Plugin {
	return {
		name: 'sibilla-gzipped-copies',
		apply: 'build',
		closeBundle() {
			const dist = join(import.meta.dirname, 'dist')
			const assets = join(dist, 'assets')
			for (const name of readdirSync(assets)) {
				if (name.endsWith('.gz')) continue
				const body = readFileSync(join(assets, name))
				writeFileSync(join(assets, `${name}.gz`), gzipSync(body, { level: 9 }))
			}
			writeFileSync(join(dist, PLACEHOLDER), placeholder)
		},
	}
}

// A clean checkout carries this file: `go:embed` refuses an empty folder, and the
// console says it was built without its application rather than failing to build.
const PLACEHOLDER = '.gitkeep'
const placeholder = 'This file keeps the folder in git. The application is built here, not committed.\n'

// consoleURL is the console `make env-up` runs, which `make console-dev` talks
// to: Vite serves the sources and passes every call of ours on to it, so a
// person sees the application they are editing against a real platform.
const consoleURL = process.env.SIBILLA_CONSOLE_URL ?? 'https://console.sibilla.localhost:18443'

// The application is served by the Go console under /assets/, so every asset
// address is built from the root of that server and nothing is fetched from
// anywhere else.
export default defineConfig({
	plugins: [react(), gzippedCopies()],
	base: '/',
	server: {
		// The console's own address, so the session cookie and the Origin a write
		// carries are the ones it expects. The environment's CA is not in Vite's
		// trust store, so its certificate is not verified here.
		proxy: Object.fromEntries(
			['/_console', '/api', '/static', '/assets'].map((path) => [
				path,
				{ target: consoleURL, changeOrigin: true, secure: false },
			]),
		),
	},
	build: {
		outDir: 'dist',
		emptyOutDir: true,
		assetsDir: 'assets',
		sourcemap: false,
		reportCompressedSize: false,
		rollupOptions: {
			output: {
				entryFileNames: 'assets/[name]-[hash].js',
				chunkFileNames: 'assets/[name]-[hash].js',
				assetFileNames: 'assets/[name]-[hash][extname]',
			},
		},
	},
})
