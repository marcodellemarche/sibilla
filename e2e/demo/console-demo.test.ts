// The tour of the console (make demo): built, served as plain files under a
// sub-path with a 404.html for any other address, and walked in Chromium at phone and desktop width. Every page renders,
// the writes hold until a reload, and no request leaves the page's origin.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { spawnSync } from 'node:child_process'
import { createServer, type Server } from 'node:http'
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync } from 'node:fs'
import type { AddressInfo } from 'node:net'
import { extname, join, normalize } from 'node:path'
import { chromium, type Browser, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { repoRoot } from '../src/env.ts'

declare const document: any
declare const window: any

const tour = join(repoRoot, 'dist', 'demo')
const consoleDist = join(repoRoot, 'cmd', 'sibilla-console', 'web', 'dist')
const shots = join(repoRoot, '.cache', 'console-demo')
// GitHub Pages serves a repository's site under its name: the tour must work there.
const base = process.env.DEMO_BASE || '/sibilla/'

const tidepool = 'tdpqlmxwvrkhzncbaysf'
const fieldnotes = 'fldntsqzkvmwhrxpbcya'

// Every page of a project: the heading it shows, and a text that is there only
// once its own data is in (or the still of Studio it shows in the frame's place).
const projectPages: { path: string; heading: string; ready?: string; still?: string }[] = [
	{ path: '', heading: 'Overview', ready: 'deploy-bot@example.com' },
	{ path: 'site', heading: 'Site', ready: 'tidepool.example.com' },
	{ path: 'database', heading: 'Database', still: 'database' },
	{ path: 'database/sql', heading: 'Database', still: 'sql' },
	{ path: 'database/policies', heading: 'Database', still: 'policies' },
	{ path: 'authentication', heading: 'Authentication', still: 'users' },
	{ path: 'mail', heading: 'Mail', ready: 'Your Tidepool sign-in link' },
	{ path: 'storage', heading: 'Storage', still: 'storage' },
	{ path: 'functions', heading: 'Functions', ready: 'resize-photo' },
	{ path: 'realtime', heading: 'Realtime', still: 'realtime' },
	{ path: 'settings', heading: 'Settings', ready: 'STRIPE_SECRET' },
]

const types: Record<string, string> = {
	'.html': 'text/html; charset=utf-8',
	'.js': 'text/javascript',
	'.css': 'text/css',
	'.svg': 'image/svg+xml',
	'.png': 'image/png',
}

let server: Server
let origin = ''
let browser: Browser
const outside: string[] = []
const errors: string[] = []

// A plain static server, as GitHub Pages is: files under the sub-path, and its
// 404.html, with a 404, for any other address under it.
function serve(): Promise<void> {
	server = createServer((request, response) => {
		const path = new URL(request.url ?? '/', 'http://localhost').pathname
		if (!path.startsWith(base)) {
			response.writeHead(404).end()
			return
		}
		let file = normalize(join(tour, decodeURIComponent(path.slice(base.length))))
		if (!file.startsWith(tour)) {
			response.writeHead(404).end()
			return
		}
		if (existsSync(file) && statSync(file).isDirectory()) file = join(file, 'index.html')
		if (!existsSync(file)) {
			response.writeHead(404, { 'Content-Type': types['.html'] })
			response.end(readFileSync(join(tour, '404.html')))
			return
		}
		response.writeHead(200, { 'Content-Type': types[extname(file)] ?? 'application/octet-stream' })
		response.end(readFileSync(file))
	})
	return new Promise((resolve) => {
		server.listen(0, '127.0.0.1', () => {
			origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
			resolve()
		})
	})
}

function build(args: string[], cwd: string): void {
	const built = spawnSync(args[0] ?? '', args.slice(1), { cwd, encoding: 'utf8' })
	assert.equal(built.status, 0, `${args.join(' ')} failed:\n${built.stdout}${built.stderr}`)
}

before(async () => {
	build(['make', '--no-print-directory', 'demo'], repoRoot)
	ensureChromium()
	await serve()
	browser = await chromium.launch()
	mkdirSync(shots, { recursive: true })
})

after(async () => {
	await browser?.close()
	server?.close()
})

async function open(width: number): Promise<Page> {
	const context = await browser.newContext({ viewport: { width, height: width < 600 ? 844 : 900 }, colorScheme: 'dark' })
	const page = await context.newPage()
	// A page opened at its own address is the host's 404.html, answered with a
	// 404 that Chromium logs as an error. Any other 404 is one.
	const pages = new Set<string>()
	page.on('request', (request) => {
		const url = request.url()
		if (url.startsWith('data:') || url.startsWith('about:')) return
		if (new URL(url).origin !== origin) outside.push(url)
		if (request.resourceType() === 'document') pages.add(url)
	})
	page.on('console', (message) => {
		if (message.type() !== 'error') return
		const at = message.location().url
		if (pages.has(at) && message.text().includes('status of 404')) return
		errors.push(`${message.text()} ${at}`)
	})
	page.on('pageerror', (error) => errors.push(error.message))
	return page
}

// address is a page of the tour as the browser shows it: under the base, no `#`.
const address = (route: string): string => `${origin}${base}${route.replace(/^\//, '')}`

function assertAt(page: Page, route: string): void {
	assert.equal(page.url(), address(route))
}

async function fillSignIn(page: Page): Promise<void> {
	await page.getByLabel('Email').fill('visitor@example.com')
	await page.getByLabel('Password').fill('anything')
	await page.getByRole('button', { name: 'Sign in' }).click()
}

async function signIn(page: Page): Promise<void> {
	await page.goto(`${origin}${base}`)
	await fillSignIn(page)
	await page.getByRole('heading', { name: 'Projects', level: 1 }).waitFor()
	assertAt(page, '/projects')
}

// go moves inside the running tour, as a link does: a load of the address would
// start the made-up platform over and sign the visitor out.
async function go(page: Page, route: string): Promise<void> {
	await page.evaluate((url: string) => {
		window.history.pushState(null, '', url)
		window.dispatchEvent(new window.PopStateEvent('popstate'))
	}, address(route))
	assertAt(page, route)
}

async function noSidewaysScroll(page: Page, what: string): Promise<void> {
	const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	assert.ok(overflow <= 0, `${what} scrolls sideways by ${overflow} px`)
}

for (const width of [390, 1440]) {
	test(`every page renders at ${width} px`, async () => {
		const page = await open(width)
		await signIn(page)

		// The bar is on every page, with its two links out.
		const bar = page.getByRole('note')
		await bar.getByRole('link', { name: 'Repository' }).waitFor()
		assert.match((await bar.getByRole('link', { name: 'Install' }).getAttribute('href')) ?? '', /docs\/install\.md$/)

		const rows = page.locator('tbody tr')
		await rows.nth(3).waitFor()
		assert.equal(await rows.count(), 4)
		await page.getByRole('link', { name: 'tidepool', exact: true }).waitFor()
		await page.getByText('coming up').first().waitFor()
		await page.getByRole('link', { name: `${tidepool}.site.sibilla.example.com` }).waitFor()
		await noSidewaysScroll(page, 'Projects')
		await page.screenshot({ path: join(shots, `projects-${width}.png`), fullPage: true })

		for (const one of projectPages) {
			await go(page, `/projects/${tidepool}${one.path === '' ? '' : `/${one.path}`}`)
			await page.getByRole('heading', { name: one.heading, level: 1 }).waitFor()
			if (one.ready !== undefined) await page.getByText(one.ready).first().waitFor()
			if (one.path === 'mail') {
				// The preview is drawn in the page, from the template being edited.
				await page.frameLocator('.mail-preview-frame').getByRole('heading', { name: 'Sign in to Tidepool' }).waitFor()
			}
			if (one.path === '') {
				await page.waitForFunction(() =>
					[...document.querySelectorAll('input')].some((input: any) => input.value.startsWith('sb_publishable_')),
				)
			}
			if (one.still !== undefined) {
				const still = page.locator('.studio-still img')
				await still.waitFor()
				assert.ok(
					await still.evaluate((image: any) => image.complete && image.naturalWidth > 0),
					`the still of ${one.path} did not load`,
				)
				assert.match((await still.getAttribute('src')) ?? '', new RegExp(`studio/${one.still}\\.png$`))
			}
			await noSidewaysScroll(page, one.path === '' ? 'Overview' : one.path)
			const name = one.path === '' ? 'overview' : one.path.replaceAll('/', '-')
			await page.screenshot({ path: join(shots, `${name}-${width}.png`), fullPage: one.still === undefined })
		}

		// The project coming up says so instead of a frame.
		await go(page, `/projects/${fieldnotes}/database`)
		await page.locator('.notice', { hasText: 'The backend opens once the project is healthy' }).waitFor()

		await go(page, '/access-tokens')
		await page.getByRole('heading', { name: 'Access tokens', level: 1 }).waitFor()
		await page.getByRole('cell', { name: 'laptop', exact: true }).waitFor()
		await noSidewaysScroll(page, 'Access tokens')
		await page.screenshot({ path: join(shots, `access-tokens-${width}.png`), fullPage: true })

		await page.context().close()
	})
}

test('writes hold until a reload', async () => {
	const page = await open(1440)
	await signIn(page)

	// A deploy made live, then the rollback to the one before.
	await go(page, `/projects/${tidepool}/site`)
	await page.getByRole('button', { name: 'Make deploy 7 live' }).click()
	await page.getByText('deploy 7 is live').waitFor()
	await page.getByRole('button', { name: 'Roll back to deploy 6' }).click()
	await page.getByText('deploy 6 is live').waitFor()
	await page.getByRole('button', { name: 'Make deploy 7 live' }).waitFor()

	// A new project comes up by itself.
	await go(page, '/projects')
	await page.getByRole('button', { name: 'New project' }).click()
	await page.getByLabel('Name').fill('harbor')
	await page.getByRole('dialog').getByRole('button', { name: /Create/ }).click()
	await page.waitForURL(new RegExp(`^${address('/projects/')}[a-z0-9]{20}$`))
	await page.getByText('coming up').first().waitFor()
	// The menu's backend entries turn into links once the project is healthy.
	await page.getByRole('link', { name: 'Database' }).waitFor({ timeout: 20000 })
	await go(page, '/projects')
	await page.getByRole('link', { name: 'harbor', exact: true }).waitFor()

	// A token revoked leaves the list of active ones.
	await go(page, '/access-tokens')
	await page.locator('tr', { has: page.getByRole('cell', { name: 'laptop', exact: true }) }).getByRole('button', { name: 'Revoke' }).click()
	await page.getByRole('dialog').getByRole('button', { name: 'Revoke laptop' }).click()
	await page.getByRole('dialog').waitFor({ state: 'detached' })
	assert.equal(await page.getByRole('cell', { name: 'laptop', exact: true }).count(), 0)

	// A setting saved is there when the page is opened again.
	await go(page, `/projects/${tidepool}/settings`)
	const siteURL = page.getByLabel('Site URL')
	await siteURL.fill('https://shore.example.com')
	await page.getByRole('button', { name: 'Save sign-in addresses' }).click()
	await page.waitForFunction(() =>
		[...document.querySelectorAll('button')].some((button: any) => button.textContent === 'Save sign-in addresses' && button.disabled),
	)
	await go(page, `/projects/${tidepool}`)
	await go(page, `/projects/${tidepool}/settings`)
	assert.equal(await page.getByLabel('Site URL').inputValue(), 'https://shore.example.com')

	// A reload starts over: signed out, and the made-up platform as it was.
	await page.reload()
	await page.getByRole('button', { name: 'Sign in' }).waitFor()
	await signIn(page)
	assert.equal(await page.getByRole('link', { name: 'harbor', exact: true }).count(), 0)
	await go(page, `/projects/${tidepool}/settings`)
	await page.getByLabel('Site URL').waitFor()
	await page.waitForFunction(() => document.querySelector('#site-url')?.value !== '')
	assert.equal(await page.getByLabel('Site URL').inputValue(), 'https://tidepool.example.com')
	await page.context().close()
})

test('a deep address works opened directly and after a reload', async () => {
	const page = await open(1440)
	const site = `/projects/${tidepool}/site`

	const first = await page.goto(address(site))
	assert.equal(first?.status(), 404, 'the deep address is not a file, so the host answers with its 404.html')
	await page.getByRole('button', { name: 'Sign in' }).waitFor()
	assert.equal(page.url().includes('#'), false)
	await fillSignIn(page)
	await page.getByRole('heading', { name: 'Site', level: 1 }).waitFor()
	await page.getByText('tidepool.example.com').first().waitFor()
	assertAt(page, site)

	// The mark loads from the base on a deep page too.
	const mark = page.locator('img[src$="static/mark.svg"]').first()
	assert.ok(await mark.evaluate((image: any) => image.complete && image.naturalWidth > 0), 'the mark did not load')

	await page.reload()
	await page.getByRole('button', { name: 'Sign in' }).waitFor()
	await fillSignIn(page)
	await page.getByRole('heading', { name: 'Site', level: 1 }).waitFor()
	assertAt(page, site)

	// A link inside the tour keeps the base.
	await page.getByRole('link', { name: 'Settings' }).first().click()
	await page.getByRole('heading', { name: 'Settings', level: 1 }).waitFor()
	assertAt(page, `/projects/${tidepool}/settings`)
	await page.context().close()
})

test('no request leaves the page and nothing is logged as an error', () => {
	assert.deepEqual(outside, [])
	assert.deepEqual(errors, [])
})

test('the production console has none of the tour', () => {
	build(['npm', 'run', '--silent', 'build'], join(repoRoot, 'cmd', 'sibilla-console', 'web'))
	const assets = join(consoleDist, 'assets')
	const bundle = readdirSync(assets)
		.filter((name) => name.endsWith('.js') || name.endsWith('.css'))
		.map((name) => readFileSync(join(assets, name), 'utf8'))
		.join('\n')
	for (const marker of ['tidepool', 'Lantern Works', 'sb_publishable_', 'demo-bar', 'studio-still', 'installDemoPlatform']) {
		assert.equal(bundle.includes(marker), false, `the production bundle holds ${marker}`)
	}
	assert.equal(existsSync(join(consoleDist, 'studio')), false, 'the production build carries the Studio stills')
})
