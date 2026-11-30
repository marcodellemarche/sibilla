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
const flyer = 'flyersqkmwzvhxbcnpta'
const postcard = 'pstcrdvnhqmwzlkxbyje'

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

// A broken answer is one the tour gives instead of the made-up platform's: the
// page sees it as the console would answer it. `hold` keeps it until released.
type Broken = { path: string; method?: string; status: number; body: unknown; hold?: boolean }

async function open(width: number, colorScheme: 'dark' | 'light' = 'dark', broken: Broken[] = []): Promise<Page> {
	const context = await browser.newContext({ viewport: { width, height: width < 600 ? 844 : 900 }, colorScheme })
	// The tour installs its own fetch when it starts, so the one it installs is
	// wrapped as it is set.
	await context.addInitScript((initial: Broken[]) => {
		const page = window as any
		page.broken = initial
		page.sent = {} as Record<string, number>
		page.release = () => undefined
		let inner = page.fetch
		Object.defineProperty(page, 'fetch', {
			configurable: true,
			set: (value: unknown) => {
				inner = value
			},
			get: () => async (input: any, init?: any) => {
				const url = new URL(typeof input === 'string' ? input : (input.url ?? String(input)), page.location.href)
				const method = (init?.method ?? 'GET').toUpperCase()
				const rule = (page.broken as Broken[]).find((one) => new RegExp(one.path).test(url.pathname) && (one.method ?? 'GET') === method)
				if (rule === undefined) return await inner(input, init)
				page.sent[rule.path] = (page.sent[rule.path] ?? 0) + 1
				if (rule.hold === true) await new Promise((resolve) => (page.release = resolve))
				return new page.Response(JSON.stringify(rule.body), { status: rule.status, headers: { 'Content-Type': 'application/json' } })
			},
		})
	}, broken)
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

async function assertTitle(page: Page, what: string, exact?: string): Promise<void> {
	const shown = await page.title()
	assert.match(shown, / · Sibilla$/, `${what} has the title ${shown}`)
	if (exact !== undefined) assert.equal(shown, exact, `${what} has the title ${shown}`)
}

for (const [width, scheme] of [[390, 'dark'], [390, 'light'], [1440, 'dark'], [1440, 'light']] as const) {
	test(`every page renders at ${width} px in the ${scheme} scheme`, async () => {
		const page = await open(width, scheme)
		await page.goto(`${origin}${base}`)
		await page.getByRole('button', { name: 'Sign in' }).waitFor()
		await assertTitle(page, 'the sign-in page', 'Sign in · Sibilla')
		await noSidewaysScroll(page, 'the sign-in page')
		await page.screenshot({ path: join(shots, `sign-in-${width}-${scheme}.png`), fullPage: true })
		await fillSignIn(page)
		await page.getByRole('heading', { name: 'Projects', level: 1 }).waitFor()

		// The bar is on every page, with its two links out.
		const bar = page.getByRole('note')
		await bar.getByRole('link', { name: 'Repository' }).waitFor()
		assert.match((await bar.getByRole('link', { name: 'Install' }).getAttribute('href')) ?? '', /docs\/install\.md$/)

		const rows = page.locator('tbody tr')
		await rows.nth(4).waitFor()
		assert.equal(await rows.count(), 5)
		await page.locator('tr', { has: page.getByRole('link', { name: 'flyer', exact: true }) }).getByText('site only').waitFor()
		await page.getByRole('link', { name: 'tidepool', exact: true }).waitFor()
		await page.getByText('coming up').first().waitFor()
		await page.getByRole('link', { name: `${tidepool}.site.sibilla.example.com` }).waitFor()
		await noSidewaysScroll(page, 'Projects')
		await assertTitle(page, 'Projects', 'Projects · Sibilla')
		await page.screenshot({ path: join(shots, `projects-${width}-${scheme}.png`), fullPage: true })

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
			await assertTitle(page, one.path === '' ? 'Overview' : one.path)
			const name = one.path === '' ? 'overview' : one.path.replaceAll('/', '-')
			await page.screenshot({ path: join(shots, `${name}-${width}-${scheme}.png`), fullPage: one.still === undefined })
		}

		// The project coming up says so instead of a frame.
		await go(page, `/projects/${fieldnotes}/database`)
		await page.locator('.notice', { hasText: 'The backend opens once the project is healthy' }).waitFor()

		await siteOnlyPages(page, width, scheme)

		await go(page, '/access-tokens')
		await page.getByRole('heading', { name: 'Access tokens', level: 1 }).waitFor()
		await page.getByRole('cell', { name: 'laptop', exact: true }).waitFor()
		await noSidewaysScroll(page, 'Access tokens')
		await assertTitle(page, 'Access tokens', 'Access tokens · Sibilla')
		await page.screenshot({ path: join(shots, `access-tokens-${width}-${scheme}.png`), fullPage: true })

		for (const [route, heading, title, file] of [
			['/projects/aaaaaaaaaaaaaaaaaaaa', 'No such project', 'No such project · Sibilla', 'unknown-project'],
			['/nowhere', 'This page does not exist', 'Not found · Sibilla', 'not-found'],
		] as const) {
			await go(page, route)
			await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
			await assertTitle(page, route, title)
			await noSidewaysScroll(page, route)
			await page.screenshot({ path: join(shots, `${file}-${width}-${scheme}.png`), fullPage: true })
		}

		await page.context().close()
	})
}

// siteOnlyPages walks the project with no backend: its menu has no Backend
// group, and each of its pages has the site and Add backend in their place.
async function siteOnlyPages(page: Page, width: number, scheme: string): Promise<void> {
	await go(page, `/projects/${flyer}`)
	await page.getByRole('heading', { name: 'Overview', level: 1 }).waitFor()
	await page.getByRole('link', { name: `${flyer}.site.sibilla.example.com` }).waitFor()
	await page.getByRole('button', { name: 'Add backend' }).waitFor()
	assert.equal(await page.getByText('Connect your app').count(), 0, 'a project with no backend says how to connect to one')
	assert.deepEqual(await page.$$eval('.menu-group > p', (all: any[]) => all.map((each) => each.textContent)), ['App', 'Project'])
	await noSidewaysScroll(page, 'the overview of a site only project')
	await page.screenshot({ path: join(shots, `site-only-overview-${width}-${scheme}.png`), fullPage: true })

	await go(page, `/projects/${flyer}/site`)
	await page.getByRole('heading', { name: 'Site', level: 1 }).waitFor()
	await page.getByText('flyer.example.com').first().waitFor()
	await noSidewaysScroll(page, 'the site of a site only project')

	await go(page, `/projects/${flyer}/settings`)
	await page.getByRole('heading', { name: 'Settings', level: 1 }).waitFor()
	await page.getByRole('button', { name: 'Add backend' }).waitFor()
	assert.deepEqual(await page.$$eval('section.card h2', (all: any[]) => all.map((each) => each.textContent)), ['General', 'Backend', 'Delete flyer'])
	assert.match((await page.locator('section.card-danger').textContent()) ?? '', /The site and its domains go with it/)
	await noSidewaysScroll(page, 'the settings of a site only project')
	await page.screenshot({ path: join(shots, `site-only-settings-${width}-${scheme}.png`), fullPage: true })

	// A backend page reached by its address offers the backend instead.
	await go(page, `/projects/${flyer}/database`)
	await page.getByRole('heading', { name: 'Database', level: 1 }).waitFor()
	await page.getByRole('button', { name: 'Add backend' }).waitFor()
	assert.equal(await page.locator('.studio-still').count(), 0, 'a project with no backend shows Studio')
}

// The app's Site page, as it opens: the image deploys with their states, the
// reasons of the failed ones, the variables, the credentials and the logs.
for (const scheme of ['dark', 'light'] as const) {
	for (const width of [390, 1440]) {
		test(`the app of a site in the ${scheme} scheme at ${width} px`, async () => {
			const page = await open(width, scheme)
			await signIn(page)
			await go(page, `/projects/${postcard}/site`)
			await page.getByRole('heading', { name: 'Site', level: 1 }).waitFor()
			await page.getByText('ghcr.io/lantern-works/postcard:1.2.1').first().waitFor()
			await page.getByText('RESEND_API_KEY is not set').waitFor()
			await page.getByText('the image could not be pulled').waitFor()
			await page.getByRole('heading', { name: 'Variables' }).waitFor()
			await page.getByText('NEXT_PUBLIC_SITE_URL').waitFor()
			await page.getByText('lantern-deploy').waitFor()
			await page.locator('pre.app-logs', { hasText: 'Ready in 412ms' }).waitFor()
			assert.match((await page.locator('.site-facts').textContent()) ?? '', /deploy 4, deployed .* sha256:[0-9a-f]{12}/)
			await noSidewaysScroll(page, 'the site of an app')
			await page.screenshot({ path: join(shots, `site-app-${width}-${scheme}.png`), fullPage: true })

			await go(page, `/projects/${postcard}`)
			await page.getByRole('heading', { name: 'Overview', level: 1 }).waitFor()
			await page.locator('.facts', { hasText: 'ghcr.io/lantern-works/postcard:1.2.1' }).waitFor()
			await page.context().close()
		})
	}
}

test('an app is changed from its Site page, and a failed image is tried again', async () => {
	const page = await open(390)
	await signIn(page)
	await go(page, `/projects/${postcard}/site`)
	const variables = page.locator('section', { has: page.getByRole('heading', { name: 'Variables' }) })
	await variables.getByText('STRIPE_SECRET').waitFor()

	// A new variable: the value goes in and never comes back.
	await variables.getByRole('button', { name: 'Add variable' }).click()
	let dialog = page.getByRole('dialog')
	await dialog.getByLabel('Name').fill('RESEND_API_KEY')
	await dialog.getByLabel('Value').fill('re_live_7Hq')
	await noSidewaysScroll(page, 'the variable dialog')
	await page.screenshot({ path: join(shots, 'site-app-variable-390.png') })
	await dialog.getByRole('button', { name: 'Add variable' }).click()
	await dialog.waitFor({ state: 'detached' })
	await variables.getByText('RESEND_API_KEY is set. The app restarts with it.').waitFor()
	assert.equal(await page.getByText('re_live_7Hq').count(), 0, 'a value is shown back')

	// A name the platform refuses is its own message, in the dialog.
	await variables.getByRole('button', { name: 'Add variable' }).click()
	dialog = page.getByRole('dialog')
	await dialog.getByLabel('Name').fill('PORT')
	await dialog.getByRole('button', { name: 'Add variable' }).click()
	await dialog.getByText('PORT is set by the platform').waitFor()
	await dialog.getByRole('button', { name: 'Cancel' }).click()

	// Replace keeps the name, Remove asks first.
	await variables.getByRole('button', { name: 'Replace STRIPE_SECRET' }).click()
	dialog = page.getByRole('dialog')
	assert.equal(await dialog.getByLabel('Name').inputValue(), 'STRIPE_SECRET')
	assert.equal(await dialog.getByLabel('Value').inputValue(), '', 'the old value is shown back')
	await dialog.getByLabel('Value').fill('sk_live_new')
	await dialog.getByRole('button', { name: 'Replace STRIPE_SECRET' }).click()
	await dialog.waitFor({ state: 'detached' })
	await variables.getByRole('button', { name: 'Remove STRIPE_SECRET' }).click()
	await page.getByRole('dialog').getByRole('button', { name: 'Remove STRIPE_SECRET' }).click()
	await variables.getByText('STRIPE_SECRET is removed. The app restarts without it.').waitFor()
	assert.equal(await variables.locator('.secret-name', { hasText: 'STRIPE_SECRET' }).count(), 0)

	// The registry credentials: replaced, then removed.
	const registry = page.locator('section', { has: page.getByRole('heading', { name: 'Registry' }) })
	await registry.getByRole('button', { name: 'Replace credentials' }).click()
	dialog = page.getByRole('dialog')
	assert.equal(await dialog.getByLabel('Registry').inputValue(), 'ghcr.io')
	assert.equal(await dialog.getByLabel('Token').inputValue(), '', 'the token is shown back')
	await dialog.getByLabel('User').fill('ci-bot')
	await dialog.getByLabel('Token').fill('ghp_secret')
	await dialog.getByRole('button', { name: 'Save credentials' }).click()
	await dialog.waitFor({ state: 'detached' })
	await registry.getByText('ci-bot').waitFor()
	await registry.getByRole('button', { name: 'Remove credentials' }).click()
	await page.getByRole('dialog').getByRole('button', { name: 'Remove credentials for ghcr.io' }).click()
	await registry.getByText('No credentials.').waitFor()
	await registry.getByRole('button', { name: 'Set credentials' }).waitFor()

	// The logs of the run before the last restart, and back.
	const logs = page.locator('section', { has: page.getByRole('heading', { name: 'Logs' }) })
	await logs.getByRole('button', { name: 'Previous' }).click()
	assert.equal(await logs.getByRole('button', { name: 'Previous' }).getAttribute('aria-pressed'), 'true')
	await logs.locator('pre.app-logs', { hasText: 'heap out of memory' }).waitFor()
	await page.screenshot({ path: join(shots, 'site-app-previous-logs-390.png'), fullPage: true })
	await logs.getByRole('button', { name: 'Current' }).click()
	await logs.locator('pre.app-logs', { hasText: 'Ready in 412ms' }).waitFor()
	await logs.getByRole('button', { name: 'Refresh' }).click()
	await logs.getByRole('button', { name: 'Refresh' }).waitFor()

	// The failed image tried again: pending, then live once its app is ready.
	await page.getByRole('button', { name: 'Make deploy 5 live' }).click()
	await page.locator('.notice', { hasText: 'deploy 5 is pending' }).waitFor()
	await page.locator('.site-facts', { hasText: 'pending' }).waitFor()
	await page.screenshot({ path: join(shots, 'site-app-pending-390.png'), fullPage: true })
	await page.locator('.site-facts', { hasText: 'deploy 5, deployed' }).waitFor({ timeout: 20000 })

	// Back to files: the app's cards go with it.
	await page.getByRole('button', { name: 'Roll back to deploy 2' }).click()
	await page.locator('.notice', { hasText: 'deploy 2 is live' }).waitFor()
	await page.getByRole('heading', { name: 'Variables' }).waitFor({ state: 'detached' })
	await noSidewaysScroll(page, 'the site of an app after the rollback')
	await page.context().close()
})

test('a backend is added to a site and removed again, and a project is made without one', async () => {
	for (const width of [390, 1440]) {
		const page = await open(width)
		await signIn(page)
		await go(page, `/projects/${flyer}`)
		await page.getByRole('button', { name: 'Add backend' }).click()
		const adding = page.getByRole('dialog')
		await adding.getByText('the site, its domains, its address').waitFor()
		await noSidewaysScroll(page, 'the add dialog')
		await page.screenshot({ path: join(shots, `add-backend-${width}.png`) })
		await adding.getByRole('button', { name: 'Add backend' }).click()
		await adding.waitFor({ state: 'detached' })
		await page.locator('.project-header').getByText('coming up').waitFor()
		// It comes up like a new project: the backend entries become links, and the keys arrive.
		await page.locator('a.menu-entry', { hasText: 'Database' }).waitFor({ state: 'attached', timeout: 20000 })
		await page.waitForFunction(() =>
			[...document.querySelectorAll('input')].some((input: any) => input.value.startsWith('sb_publishable_')),
		)
		await page.getByRole('link', { name: `${flyer}.site.sibilla.example.com` }).waitFor()

		await go(page, `/projects/${flyer}/settings`)
		await page.getByRole('button', { name: 'Remove backend' }).click()
		const removing = page.getByRole('dialog')
		await removing.getByText('the backup bucket').waitFor()
		const submit = removing.getByRole('button', { name: 'Remove the backend of flyer' })
		assert.equal(await submit.isDisabled(), true, 'the removal is enabled with nothing typed')
		await removing.getByLabel('Type flyer to confirm').fill('not flyer')
		assert.equal(await submit.isDisabled(), true, 'the removal is enabled with another name')
		await removing.getByLabel('Type flyer to confirm').fill('flyer')
		await noSidewaysScroll(page, 'the remove dialog')
		await page.screenshot({ path: join(shots, `remove-backend-${width}.png`) })
		await submit.click()
		await removing.waitFor({ state: 'detached' })
		await page.locator('.project-header').getByText('removing backend').waitFor()
		await page.locator('.project-header').getByText('site only').waitFor({ timeout: 20000 })
		assert.equal(await page.locator('.menu-entry', { hasText: 'Database' }).count(), 0, 'the menu still has the backend')
		await page.context().close()
	}

	const page = await open(390)
	await signIn(page)
	await page.getByRole('button', { name: 'New project' }).click()
	await page.getByLabel('Name').fill('leaflet')
	const backend = page.getByRole('switch', { name: 'Backend' })
	assert.equal(await backend.isChecked(), true, 'the Backend switch is off by default')
	await backend.click()
	assert.equal(await backend.isChecked(), false)
	await page.screenshot({ path: join(shots, 'new-project-site-only-390.png') })
	await page.getByRole('dialog').getByRole('button', { name: /Create/ }).click()
	await page.waitForURL(new RegExp(`^${address('/projects/')}[a-z0-9]{20}$`))
	await page.locator('.project-header').getByText('site only').waitFor()
	await page.getByRole('button', { name: 'Add backend' }).waitFor()
	await page.context().close()
})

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

const badDay = { message: 'the platform is having a bad day' }

test('a poll that fails keeps the page and says the refresh did not happen, and Try again reads it again', async () => {
	// kept is what the page read, without the times that move with the clock.
	for (const [route, path, kept] of [
		[`/projects/${tidepool}`, `^/api/v1/projects/${tidepool}$`, 'h1'],
		[`/projects/${tidepool}/site`, `^/api/platform/projects/${tidepool}/site$`, 'table tbody tr td:first-child'],
	] as const) {
		const page = await open(1440)
		await page.clock.install()
		await signIn(page)
		await go(page, route)
		await page.locator(`${kept}:not(:has(.skeleton))`).first().waitFor()
		await page.getByText('tidepool').first().waitFor()
		const before = await page.locator(kept).allTextContents()

		await page.evaluate((rule: Broken) => {
			window.broken.push(rule)
		}, { path, status: 502, body: badDay })
		await page.clock.fastForward('00:31')
		const notice = page.locator('.notice-warning', { hasText: 'did not happen' })
		await notice.waitFor()
		assert.match((await notice.textContent()) ?? '', /the platform is having a bad day/, `${route}: the notice is not the API's message`)
		assert.deepEqual(await page.locator(kept).allTextContents(), before, `${route}: the page lost what it read when a poll failed`)

		await page.evaluate(() => {
			window.broken.length = 0
		})
		await notice.getByRole('button', { name: 'Try again' }).click()
		await notice.waitFor({ state: 'detached' })
		assert.deepEqual(await page.locator(kept).allTextContents(), before, `${route}: the retry changed the page`)
		await page.context().close()
	}
})

test('a sign-out the console refuses leaves the person signed in', async () => {
	const page = await open(1440, 'dark', [{ path: '^/_console/sign-out$', method: 'POST', status: 502, body: { message: 'the platform API is not reachable' } }])
	await signIn(page)
	await page.locator('.site-header').getByRole('button', { name: 'Sign out' }).click()
	await page.locator('.notice-danger', { hasText: 'still signed in' }).waitFor()
	assertAt(page, '/projects')
	await page.context().close()
})

test('a console that cannot be asked says so, and Try again asks again', async () => {
	const page = await open(1440, 'dark', [{ path: '^/_console/session$', status: 502, body: { message: 'the console is not reachable' } }])
	await page.goto(address('/projects'))
	await page.getByRole('heading', { name: 'The console is not reachable', level: 1 }).waitFor()
	assert.match((await page.textContent('body')) ?? '', /the console is not reachable/)
	await page.evaluate(() => {
		window.broken.length = 0
	})
	await page.getByRole('button', { name: 'Try again' }).click()
	await page.getByRole('button', { name: 'Sign in' }).waitFor()
	await page.context().close()
})

test('a rollback the platform does not confirm says it may have happened, and is not sent twice', async () => {
	const path = `^/api/platform/projects/${tidepool}/site/rollback$`
	const page = await open(1440, 'dark', [{ path, method: 'POST', status: 502, body: badDay, hold: true }])
	await signIn(page)
	await go(page, `/projects/${tidepool}/site`)
	const rows = page.locator('table tbody tr')
	await rows.nth(1).waitFor()
	const count = await rows.count()
	await page.locator('table tbody button:not([disabled])').first().click()
	await page.waitForFunction(() => document.querySelectorAll('table tbody button:not([disabled])').length === 0)
	await page.evaluate(() => window.release())
	const notice = page.locator('.notice')
	await notice.waitFor()
	const text = (await notice.textContent()) ?? ''
	assert.match(text, /did not confirm the rollback/, `the page does not say the rollback was not confirmed: ${text}`)
	assert.match(text, /may have happened/)
	assert.doesNotMatch(text, /the platform is having a bad day/, 'a 5xx is reported as a plain refusal')
	assert.equal(await page.evaluate((key: string) => window.sent[key], path), 1, 'the rollback was not sent exactly once')
	assert.equal(await rows.count(), count, 'the list is gone after a rollback that was not confirmed')
	await page.context().close()
})

test('the Domains card holds a long domain and its record without scrolling sideways', async () => {
	const host = `${'a'.repeat(63)}.${'b'.repeat(40)}.example.test`
	const value = `${tidepool}.site.sibilla.example.com`
	const domain = (name: string, state: string) => ({
		host: name, url: `https://${name}`, state, reason: '', created_at: '2026-11-30T10:00:00Z', dns: { type: 'CNAME', name, value },
	})
	const domains = { domains: [domain(host, 'ready'), domain(`w.${host}`, 'waiting')] }
	for (const width of [1440, 390]) {
		const page = await open(width, 'dark', [{ path: `^/api/platform/projects/${tidepool}/site/domains$`, status: 200, body: domains }])
		await signIn(page)
		await go(page, `/projects/${tidepool}/site`)
		const card = page.locator('section.card', { has: page.getByRole('heading', { name: 'Domains' }) })
		await card.locator('.domain-list li').nth(1).waitFor()
		// Nothing in the card reaches past its edge, and nothing in it is a box that
		// scrolls sideways; text clipped for a screen reader is neither.
		const sizes = await card.evaluate((element: any) => {
			const edge = element.getBoundingClientRect().right
			const inside = [...element.querySelectorAll('*')]
			const past = inside.map((one: any) => Math.round(one.getBoundingClientRect().right - edge))
			const scrolling = inside
				.filter((one: any) => ['auto', 'scroll'].includes(window.getComputedStyle(one).overflowX))
				.map((one: any) => one.scrollWidth - one.clientWidth)
			return {
				card: element.scrollWidth - element.clientWidth,
				past: Math.max(0, ...past),
				scrolling: Math.max(0, ...scrolling),
				page: document.documentElement.scrollWidth - window.innerWidth,
			}
		})
		assert.ok(sizes.card <= 0 && sizes.past <= 0 && sizes.scrolling <= 0 && sizes.page <= 0,
			`the Domains card scrolls sideways at ${width} px: ${JSON.stringify(sizes)}`)
		// The sign-in hint is said once, however many domains are ready, and leads to Settings.
		assert.equal(await card.locator('a', { hasText: 'sign-in addresses' }).count(), 1)
		assert.equal(await card.locator('.dns-value').first().textContent(), value)
		await page.screenshot({ path: join(shots, `site-domains-${width}.png`), fullPage: true })
		await page.context().close()
	}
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
