import { copyFileSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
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

// tourBase is the path the tour is published under, GitHub Pages' by default.
const tourBase = process.env.DEMO_BASE || '/sibilla/'

// tourFiles gives the tour the mark the Go console serves, under the tour's base,
// and a 404.html that is the page itself: a static host serves it for any other
// address, and the console then reads the path.
function tourFiles(): Plugin {
	return {
		name: 'sibilla-tour-files',
		apply: 'build',
		transformIndexHtml: (html) => html.replaceAll('"/static/mark.svg"', `"${tourBase}static/mark.svg"`),
		generateBundle() {
			this.emitFile({
				type: 'asset',
				fileName: 'static/mark.svg',
				source: readFileSync(join(import.meta.dirname, '../../../docs/design/mark.svg')),
			})
		},
		closeBundle() {
			copyFileSync(join(tourOut, 'index.html'), join(tourOut, '404.html'))
		},
	}
}

// `vite build --mode demo` is the tour (make demo): static files under the tour's
// base, the stills of Studio, and the made-up platform main.tsx loads.
const tourOut = resolve(import.meta.dirname, '../../../dist/demo')

const tourBuild = defineConfig({
	plugins: [react(), tourFiles()],
	base: tourBase,
	publicDir: 'demo',
	build: {
		outDir: tourOut,
		emptyOutDir: true,
		assetsDir: 'assets',
		sourcemap: false,
		reportCompressedSize: false,
	},
})

// The application is served by the Go console under /assets/, so every asset
// address is built from the root of that server and nothing is fetched from
// anywhere else.
const consoleBuild = defineConfig({
	plugins: [react(), gzippedCopies()],
	base: '/',
	publicDir: false,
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

export default defineConfig(({ mode }) => (mode === 'demo' ? tourBuild : consoleBuild))
