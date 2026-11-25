// The backend sections in a real browser: a frame of Studio on each of the seven
// pages, a table opened in it, the tabs, back and forward, a project that comes up,
// the whole Studio in a tab, sign-out, and a phone.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { join } from 'node:path'
import { chromium, type Browser, type BrowserContext, type Frame, type Page } from 'playwright'
import { countNetworkChanges, ensureChromium, visit } from '../src/browser.ts'
import { signInWithMagicLink } from '../src/clients.ts'
import { Browser as HTTPClient, consoleCredentials, signIn as signInThroughHTTP } from '../src/console.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

declare const document: any
declare const window: any
declare const location: any
declare const history: any

const platform = target()
const consoleOrigin = new URL(platform.consoleUrl).origin
const studioHost = new RegExp(`^https://[a-z0-9]{20}\\.studio\\.${platform.domain.replaceAll('.', '\\.')}($|:)`)
const shots = join(repoRoot, '.cache', 'console-app')

// The seven pages: the console's address, the Studio path the frame has to land
// on, what Studio's own document title of that page starts with, and a word of
// its content.
type Section = {
	page: string
	studio: string
	/** What Studio's own document title of the page starts with. */
	studioTitle: string
	/** What the console calls the page: the tab, and the browser's title. */
	title: string
	/** The section's name, which is the page's heading. */
	heading: string
	word: string
}

const pages: Section[] = [
	{ page: 'database', studio: '/project/default/editor', studioTitle: 'Table Editor', title: 'Tables', heading: 'Database', word: 'Search tables' },
	{ page: 'database/sql', studio: '/project/default/sql/new', studioTitle: 'SQL Editor', title: 'SQL', heading: 'Database', word: 'Search queries' },
	{ page: 'database/policies', studio: '/project/default/database/policies', studioTitle: 'Policies', title: 'Policies', heading: 'Database', word: 'Automatically enable Row Level Security' },
	{ page: 'authentication', studio: '/project/default/auth/users', studioTitle: 'Users', title: 'Authentication', heading: 'Authentication', word: 'Add user' },
	{ page: 'storage', studio: '/project/default/storage/files', studioTitle: 'Files', title: 'Storage', heading: 'Storage', word: 'New bucket' },
	{ page: 'functions', studio: '/project/default/functions', studioTitle: 'Edge Functions', title: 'Functions', heading: 'Functions', word: 'Run server-side logic' },
	{ page: 'realtime', studio: '/project/default/realtime/inspector', studioTitle: 'Realtime Inspector', title: 'Realtime', heading: 'Realtime', word: 'Join a channel' },
]

// The table the migration of the suite makes, the one row this file writes into
// it, and the bucket the migration creates.
const table = 'notes'
const row = `a row of the sections ${Date.now()}`
const bucket = 'notes-files'

let browser: Browser
let context: BrowserContext
let page: Page
const { projectRef, projectName } = suiteContext()
const credentials = consoleCredentials()
// requests is every URL the browser asked for, so the run can prove it reached
// no host but the console's and the project's Studio.
const requests: string[] = []
// errors are the console's own pages saying something went wrong. Studio is a
// stock application in a frame and what it logs about itself is not the
// console's, so the frame's errors are counted apart.
const errors: string[] = []
const frameErrors: string[] = []
const notices: string[] = []
// networkChanges is how many requests the host's own network took away so far, and
// settledChanges how many when a frame last reached its page.
let networkChanges: () => number
let settledChanges = 0

before(async () => {
	ensureChromium()
	browser = await chromium.launch({ args: platform.browserArgs })
	context = await browser.newContext({
		ignoreHTTPSErrors: true,
		viewport: { width: 1440, height: 900 },
	})
	await context.route('**/*', (route) => {
		const url = route.request().url()
		requests.push(url)
		if (url.startsWith(consoleOrigin) || studioHost.test(url) || url.startsWith('data:') || url.startsWith('blob:')) {
			void route.continue()
			return
		}
		void route.abort()
	})
	networkChanges = countNetworkChanges(context)
	page = await context.newPage()
	watch(page)
})

after(async () => {
	await browser?.close()
})

// watch records what a page says went wrong, the console's own errors apart from
// the frame's.
function watch(one: Page): void {
	one.on('console', (message) => {
		if (message.type() !== 'error') return
		const where = message.location().url
		const text = `${one.url()} ${message.text()}`
		if (message.text().startsWith('Failed to load resource:')) notices.push(`${text} (${where})`)
		else if (studioHost.test(where) || studioHost.test(one.url())) frameErrors.push(text)
		else errors.push(`${text} (${where})`)
	})
	one.on('pageerror', (error) => {
		// A frame's error reaches the page that holds it, and a cross-origin frame's
		// arrives with no stack at all. A stack that names one of the console's own
		// scripts is the console's, and everything else here is Studio's.
		const text = `${String(error)} ${error.stack ?? ''}`
		if (text.includes(`${consoleOrigin}/assets/`)) errors.push(`${one.url()} ${text}`)
		else frameErrors.push(`${one.url()} ${text}`)
	})
}

// signIn signs the page in through the form, or finds it already signed in.
async function signIn(): Promise<void> {
	await visit(page, `${platform.consolePublicUrl}/sign-in`)
	const form = page.locator('#email')
	await form.or(page.locator('h1:has-text("Projects")')).first().waitFor({ state: 'visible', timeout: 60_000 })
	if (!(await form.isVisible())) {
		await page.waitForSelector('h1:has-text("Projects")', { timeout: 60_000 })
		return
	}
	await page.fill('#email', credentials.email)
	const projects = page.locator('h1:has-text("Projects")')
	for (;;) {
		const lost = networkChanges()
		await page.fill('#password', credentials.password)
		await page.click('button[type="submit"]')
		await projects.or(page.locator('.notice-danger')).first().waitFor({ timeout: 60_000 })
		if (networkChanges() === lost || (await projects.isVisible())) break
		console.log("   > the host's network changed and the sign-in was lost: sending it again")
	}
	await projects.waitFor({ timeout: 60_000 })
}

// openSection opens one of the console's backend pages and answers the frame it
// put Studio in, once Studio has reached the page asked for.
async function openSection(one: Section): Promise<Frame> {
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/${one.page}`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	return await frameOf(page, one.studio, one.studioTitle)
}

// frameOf waits for the frame of a section to reach its page and say which page it
// is. Studio's own routing adds to a section's path, so the path is the one the
// frame starts with, and Studio's document title is what names the page.
async function frameOf(one: Page, studio: string, title: string): Promise<Frame> {
	const deadline = Date.now() + 120_000
	let seen = { path: '', title: '', text: '' }
	let opened = Date.now()
	while (Date.now() < deadline) {
		if (networkChanges() > settledChanges && Date.now() - opened > 8_000) {
			console.log(`   > the host's network changed and the page lost ${networkChanges() - settledChanges} request(s): reloading the frame`)
			settledChanges = networkChanges()
			opened = Date.now()
			await one.click('.section-actions button:has-text("Reload")')
		}
		// The handle is read again every round: a frame that follows the ticket's
		// redirect is a document of its own, and its address changes with it.
		const element = await one.$('iframe.studio-iframe')
		const frame = element === null ? null : await element.contentFrame()
		if (frame !== null) {
			const found = await frame
				.evaluate(() => ({ path: location.pathname, title: document.title, text: document.body?.innerText ?? '' }))
				.catch(() => ({ path: '', title: '', text: '' }))
			seen = found
			// Studio's title is the page's own name, the thing open inside it and the
			// project, and a page still starting says only the product: what is open
			// is remembered between frames, so the name is looked for anywhere in it.
			if (found.path.startsWith(studio) && (found.title.includes(title) || found.text.includes(title))) {
				settledChanges = networkChanges()
				return frame
			}
		}
		await one.waitForTimeout(500)
	}
	const frames = await one.$$eval('iframe.studio-iframe', (all) => all.map((each) => each.getAttribute('src') ?? ''))
	throw new Error(
		`the frame never reached ${studio} (${title}); the frames are ${JSON.stringify(frames)}, the frame says ${JSON.stringify({ path: seen.path, title: seen.title })}`,
	)
}

// tableEntry is a table of the project in the frame's list: a link to the
// editor's own page of it, which is what opening it is. The name is anchored, so
// `notes` is not the tail of another table's name.
function tableEntry(frame: Frame, name: string) {
	return frame.locator('a[href*="/project/default/editor/"]').filter({ hasText: new RegExp(`^${name}`) }).first()
}

// shown says whether the first element a selector matches takes room on a page.
async function shown(frame: Frame, selector: string): Promise<boolean> {
	return await frame.evaluate((one) => {
		const element = document.querySelector(one)
		return element !== null && element.getClientRects().length > 0
	}, selector)
}

// ticketOfTheFrame is the address the frame on screen was opened with.
async function ticketOfTheFrame(): Promise<string> {
	return (await page.getAttribute('iframe.studio-iframe', 'src')) ?? ''
}

// stepBack and stepForward move the browser's history one entry and answer the
// backend page the console shows, or null. history.back() and not page.goBack():
// a route loads nothing, and Studio's own frame shares that history.
async function stepBack(): Promise<string | null> {
	return await step(() => history.back())
}

async function stepForward(): Promise<string | null> {
	return await step(() => history.forward())
}

// step moves the history and waits for the address to move with it, which the
// router does in its own time.
async function step(move: () => void): Promise<string | null> {
	const before = page.url()
	await page.evaluate(move)
	const deadline = Date.now() + 30_000
	while (Date.now() < deadline && page.url() === before) {
		await page.waitForTimeout(100)
	}
	return await theConsolePageShown()
}

// theConsolePageShown waits for the page on screen to be a backend page of the
// console whose frame is the page of that section, and answers which one.
async function theConsolePageShown(): Promise<string | null> {
	const deadline = Date.now() + 60_000
	while (Date.now() < deadline) {
		const path = new URL(page.url()).pathname
		const one = pages.find((each) => path === `/projects/${projectRef}/${each.page}`)
		if (one !== undefined) {
			const element = await page.$('iframe.studio-iframe')
			const frame = element === null ? null : await element.contentFrame()
			const found =
				frame === null
					? null
					: await frame
							.evaluate(() => ({ path: location.pathname, title: document.title }))
							.catch(() => null)
			if (found !== null && found.path.startsWith(one.studio) && found.title.includes(one.studioTitle)) return one.page
		}
		await page.waitForTimeout(200)
	}
	return null
}

// waitForPath waits until the console is on an address. The router moves without
// a load, so the address is polled and not a navigation waited for.
async function waitForPath(path: string, timeout = 30_000): Promise<void> {
	const deadline = Date.now() + timeout
	while (Date.now() < deadline) {
		if (new URL(page.url()).pathname === path) return
		await page.waitForTimeout(200)
	}
	throw new Error(`the console is at ${page.url()}, not at ${path}`)
}

// noSidewaysScroll fails on the sideways scroll a phone must not have.
async function noSidewaysScroll(where: string): Promise<void> {
	const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	assert.ok(overflow <= 0, `${where} scrolls sideways by ${overflow} px`)
}

// aComingProject makes a project of this file's own and answers its ref at
// once, without waiting for it: the page is what waits, and it is the thing
// this file checks.
async function aComingProject(name: string): Promise<string> {
	const token = platform.platformToken()
	const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }
	const organizations = await fetch(`${platform.apiUrl}/v1/organizations`, { headers, signal: AbortSignal.timeout(30000) })
	const org = ((await organizations.json()) as { id: string }[])[0]?.id
	if (org === undefined) throw new Error('the suite\'s token has no organization')
	const created = await fetch(`${platform.apiUrl}/v1/projects`, {
		method: 'POST',
		headers,
		body: JSON.stringify({ name, organization_slug: org }),
		signal: AbortSignal.timeout(30000),
	})
	if (created.status !== 201) throw new Error(`creating ${name} answered ${created.status}: ${await created.text()}`)
	const ref = ((await created.json()) as { ref?: string }).ref
	if (ref === undefined) throw new Error(`the create answer of ${name} names no ref`)
	return ref
}

// writeRow puts the row in the table the way a person's app would have, through
// the platform's own SQL route.
async function writeRow(): Promise<void> {
	const answer = await fetch(`${platform.apiUrl}/v1/projects/${projectRef}/database/query`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${platform.platformToken()}`, 'Content-Type': 'application/json' },
		body: JSON.stringify({ query: `insert into public.${table} (owner, body) values (gen_random_uuid(), '${row}')` }),
		signal: AbortSignal.timeout(30000),
	})
	assert.ok(answer.ok, `writing a row answered ${answer.status}: ${await answer.text()}`)
}

// waitForText waits until a frame shows a text, and fails with what it shows.
async function waitForText(frame: Frame, text: string, where: string): Promise<void> {
	const deadline = Date.now() + 90_000
	let seen = ''
	while (Date.now() < deadline) {
		seen = await frame.evaluate(() => document.body?.innerText ?? '').catch(() => '')
		if (seen.includes(text)) return
		await page.waitForTimeout(500)
	}
	throw new Error(`${where} never shows ${JSON.stringify(text)}:\n${seen.slice(0, 600)}`)
}

test('each backend page frames its own Studio page, with none of Studio’s chrome', async () => {
	await signIn()
	for (const one of pages) {
		const frame = await openSection(one)
		assert.match(new URL(frame.url()).pathname, new RegExp(`^${one.studio}(/|$)`), `the frame of ${one.page} landed on ${frame.url()}`)
		await waitForText(frame, one.word, `the frame of ${one.page}`)
		// What the proxy's stylesheet hides, at this width: Studio's own header,
		// its icon rail and its promotion card.
		assert.equal(await shown(frame, 'header.h-11'), false, `Studio's header is shown on ${one.page}`)
		assert.equal(
			await shown(frame, 'div.group.peer:has(> div > [data-sidebar="sidebar"])'),
			false,
			`Studio's icon menu is shown on ${one.page}`,
		)
		// The page's own heading, and the tab that is current.
		assert.equal((await page.textContent('.section-header h1')) ?? '', one.heading, `${one.page} has the wrong heading`)
		assert.equal(await page.title(), `${one.title} of ${projectName} · Sibilla`, `${one.page} has the wrong title`)
		if (one.heading === 'Database') {
			const current = await page.$$eval('.section-tab[aria-current="page"]', (all) => all.map((each) => each.textContent))
			assert.deepEqual(current, [one.title], `${one.page} marks ${JSON.stringify(current)} as the current tab`)
		} else {
			assert.equal(await page.locator('.section-tab').count(), 0, `${one.page} shows tabs it has none of`)
		}

		// The page is the window: the frame fills what the header leaves, and the
		// page itself never scrolls, so the frame is the only scroll bar.
		const layout = await page.evaluate(() => ({
			pageHeight: document.documentElement.scrollHeight,
			windowHeight: window.innerHeight,
			frame: (() => {
				const box = document.querySelector('iframe.studio-iframe')?.getBoundingClientRect()
				return box === undefined ? null : { top: Math.round(box.top), bottom: Math.round(box.bottom) }
			})(),
		}))
		assert.ok(layout.frame !== null, `${one.page} has no frame`)
		assert.ok(
			layout.pageHeight <= layout.windowHeight + 1,
			`${one.page} scrolls the page itself: ${layout.pageHeight} of ${layout.windowHeight} px`,
		)
		assert.ok(
			layout.frame.bottom <= layout.windowHeight + 1,
			`the frame of ${one.page} ends at ${layout.frame.bottom}, past the ${layout.windowHeight} px of the window`,
		)
		// A frame with no size shows Studio's phone layout in 300 by 150: the one
		// the stylesheet cannot fix. The frame is as wide as the page and most of
		// its height.
		const box = await page.locator('iframe.studio-iframe').boundingBox()
		assert.ok(box !== null && box.width > 700 && box.height > 400, `the frame of ${one.page} is ${JSON.stringify(box)}`)
		await noSidewaysScroll(one.page)
	}
})

test('a table the migration made is listed and opened in the frame, with its rows', async () => {
	await writeRow()
	const frame = await openSection(pages[0] as typeof pages[number])
	// The editor lists the project's tables, each a link to its own page.
	const entry = tableEntry(frame, table)
	await entry.waitFor({ timeout: 60_000 })
	await entry.click()
	await waitForText(frame, row, 'the table')
	assert.match(frame.url(), /\/project\/default\/editor\/\d+/, `the table was not opened: the frame is at ${frame.url()}`)
})

test('the tabs of Database are three pages of the console, and each opens a working frame', async () => {
	await signIn()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	await frameOf(page, '/project/default/editor', 'Table Editor')
	assert.deepEqual(
		await page.$$eval('.section-tab', (all) => all.map((each) => each.textContent)),
		['Tables', 'SQL', 'Policies'],
		'the Database page does not offer its three tabs',
	)

	await page.click('.section-tab:has-text("SQL")')
	await page.waitForSelector('.section-tab[aria-current="page"]:has-text("SQL")', { timeout: 30_000 })
	assert.equal(new URL(page.url()).pathname, `/projects/${projectRef}/database/sql`, `the SQL tab is at ${page.url()}`)
	await frameOf(page, '/project/default/sql/new', 'SQL Editor')

	await page.click('.section-tab:has-text("Policies")')
	await page.waitForSelector('.section-tab[aria-current="page"]:has-text("Policies")', { timeout: 30_000 })
	await frameOf(page, '/project/default/database/policies', 'Policies')
})

test('back and forward go through the console’s pages, each time with a working frame', async () => {
	await signIn()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	await frameOf(page, '/project/default/editor', 'Table Editor')

	await page.click('.menu-entry:has-text("Authentication")')
	await waitForPath(`/projects/${projectRef}/authentication`)
	await frameOf(page, '/project/default/auth/users', 'Users')

	await page.click('.menu-entry:has-text("Storage")')
	await waitForPath(`/projects/${projectRef}/storage`)
	await frameOf(page, '/project/default/storage/files', 'Files')


	// Two steps each way, in order, and a ticket of its own for every frame: a
	// spent one would show the API's refusal.
	const tickets = [await ticketOfTheFrame()]
	for (const [move, expected] of [
		[stepBack, 'authentication'],
		[stepBack, 'database'],
		[stepForward, 'authentication'],
		[stepForward, 'storage'],
	] as const) {
		assert.equal(await move(), expected, `a step of the history does not land on ${expected}`)
		tickets.push(await ticketOfTheFrame())
	}
	assert.equal(new Set(tickets).size, tickets.length, 'two frames were opened with the same ticket')
})

test('the menu marks the section that is open, and every backend entry is a link of the application', async () => {
	await signIn()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/storage`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	await page.waitForSelector('.menu-entry[aria-current="page"]', { timeout: 30_000 })
	const current = await page.$$eval('.menu-entry[aria-current="page"]', (all) => all.map((each) => each.textContent?.trim()))
	assert.deepEqual(current, ['Storage'], `the menu marks ${JSON.stringify(current)}`)
	// "Studio ↗" goes away from them: no entry of the menu opens a tab.
	assert.equal(await page.locator('.menu-entry .new-tab').count(), 0, 'an entry of the menu still says Studio and opens a tab')
	assert.equal(await page.locator('a.menu-entry[target]').count(), 0, 'an entry of the menu leaves the application')
})

test('a project that comes up opens its Database page by itself', async () => {
	// A project of this file's own, so the page is opened while it is coming up.
	const ref = await aComingProject(`sections-${Date.now()}`)
	try {
		await signIn()
		await visit(page, `${platform.consolePublicUrl}/projects/${ref}/database`)
		// While it is not healthy the page says so, keeps polling, and has no frame.
		await page.waitForSelector('.notice-info:has-text("healthy")', { timeout: 60_000 })
		assert.equal(await page.locator('iframe.studio-iframe').count(), 0, 'a frame was put over a project that is not healthy')
		assert.deepEqual(
			await page.$$eval('a.menu-entry', (all) => all.map((each) => each.textContent?.trim())),
			['Overview', 'Site'],
			'the menu of a project that is coming up does not open the console’s own pages, and those alone',
		)
		assert.match((await page.textContent('.notice-info')) ?? '', /coming up|healthy/, 'the notice does not say why')

		// The page polls on its own: no reload, and the frame arrives by itself.
		const navigations = await page.evaluate(() => window.performance.getEntriesByType('navigation').length)
		await frameOf(page, '/project/default/editor', 'Table Editor')
		assert.equal(
			await page.evaluate(() => window.performance.getEntriesByType('navigation').length),
			navigations,
			'the page reloaded instead of polling',
		)
		assert.equal(await page.locator('.notice-info:has-text("healthy")').count(), 0, 'the notice is still there once the project is healthy')
	} finally {
		await deleteProject(ref)
	}
})

test('Open in Studio is the whole Studio, in a tab of its own', async () => {
	await signIn()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	const [tab] = await Promise.all([context.waitForEvent('page'), page.click('a:has-text("Open in Studio")')])
	try {
		await tab.waitForURL(/\/project\/default\/editor$/, { timeout: 120_000 })
		assert.match(tab.url(), studioHost, `the tab is at ${tab.url()}`)
		const deadline = Date.now() + 120_000
		while (Date.now() < deadline) {
			const header = await tab.evaluate(() => {
				const element = document.querySelector('header.h-11')
				return element !== null && element.getClientRects().length > 0
			})
			if (header) break
			await tab.waitForTimeout(500)
		}
		// The whole Studio: its own header and menu, and none of the frame's
		// stylesheet.
		assert.equal(
			await tab.evaluate(() => {
				const element = document.querySelector('header.h-11')
				return element !== null && element.getClientRects().length > 0
			}),
			true,
			'a tab shows no Studio header',
		)
		const sheets = await tab.evaluate(() =>
			[...document.querySelectorAll('link[rel="stylesheet"]')].map((each) => each.getAttribute('href') ?? ''),
		)
		assert.equal(
			sheets.some((href) => href.includes('/_sibilla/')),
			false,
			`a tab loads the frame's stylesheet: ${JSON.stringify(sheets)}`,
		)
	} finally {
		await tab.close()
	}
})

test('a refused ticket is the API’s message and a way to try again', async () => {
	await signIn()
	// The address of a section is asked for with a POST: the browser's own
	// routing answers it, so a refusal is the page's, not a reload.
	await context.route(`**/_console/projects/${projectRef}/studio`, (route) =>
		route.fulfill({
			status: 409,
			contentType: 'application/json',
			body: JSON.stringify({ message: 'project ' + projectRef + ' is COMING_UP, its Studio is not ready' }),
		}),
	)
	try {
		await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
		await page.waitForSelector('.notice-danger', { timeout: 60_000 })
		assert.match(
			(await page.textContent('.notice-danger')) ?? '',
			/its Studio is not ready/,
			'the refusal is not the API’s message',
		)
		assert.equal(await page.locator('button:has-text("Try again")').count(), 1, 'the refusal offers no way to try again')
	} finally {
		await context.unroute(`**/_console/projects/${projectRef}/studio`)
	}
	// With the API answering again, "Try again" gets a frame.
	await page.click('button:has-text("Try again")')
	await frameOf(page, '/project/default/editor', 'Table Editor')
})

test('a frame that never answers says so, with the two ways out', async () => {
	await signIn()
	// A frame of the project's own Studio host that never answers: the request is
	// held and nothing is sent, so no `load` arrives. The page waits thirty
	// seconds and then says so.
	await context.route(`**/_sibilla/enter**`, () => {
		// Never continued: the frame is loading for as long as the test runs.
	})
	try {
		await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
		await page.waitForSelector('.notice-warning:has-text("did not answer")', { timeout: 90_000 })
		assert.equal(await page.locator('.notice-warning button:has-text("Reload")').count(), 1, 'the notice offers no Reload')
		assert.equal(await page.locator('.notice-warning a:has-text("open it in Studio")').count(), 1, 'the notice offers no way to Studio')
	} finally {
		await context.unroute(`**/_sibilla/enter**`)
	}
})

test('signing out closes the frame', async () => {
	await signIn()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
	await page.waitForSelector('.section-header h1', { timeout: 60_000 })
	await frameOf(page, '/project/default/editor', 'Table Editor')

	await page.click('.sidebar-account button:has-text("Sign out")')
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	// The page that framed Studio is gone with the session.
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/database`)
	await page.waitForURL(/\/sign-in\?next=/, { timeout: 30_000 })
	assert.equal(await page.locator('iframe.studio-iframe').count(), 0, 'a frame survived the sign-out')
})

test('at 390 px a table, the users and a bucket are reached by tapping', async () => {
	await page.setViewportSize({ width: 390, height: 844 })
	try {
		await signIn()

		// A table: the menu button of the frame is the only way to a section's
		// pages at this width, and the table is one tap further.
		const editor = await openSection(pages[0] as typeof pages[number])
		await noSidewaysScroll('the Database page at 390 px')
		// At this width Studio's header is a bar of its own, and it keeps only the two
		// buttons a finger needs: the console's sidebar has the rest.
		const topBar = 'nav[class*="h-12"]'
		assert.equal(
			await shown(editor, `${topBar} a[href="/project/default"]`),
			false,
			'the frame keeps a link back to Studio at 390 px',
		)
		assert.equal(
			await shown(editor, `${topBar} ul[data-sidebar="menu"]`),
			false,
			'the frame keeps the project switcher of Studio at 390 px',
		)
		assert.equal(
			await shown(editor, `${topBar} button:has(figure)`),
			false,
			'the frame keeps the account of Studio at 390 px',
		)
		// The bar of shortcuts that floats over the bottom of Studio is over the
		// content, and every page it leads to is in the console's own menu.
		assert.equal(
			await shown(editor, 'nav[class*="cursor-grab"]'),
			false,
			'the frame keeps the bar of shortcuts of Studio at 390 px',
		)
		const menu = editor.locator('nav button[aria-label="Open menu"]').first()
		const entry = tableEntry(editor, table)
		// Studio draws the button before it listens to it, so a tap may do nothing.
		const opened = Date.now() + 60_000
		while (!(await entry.isVisible()) && Date.now() < opened) {
			if (await menu.isVisible()) await menu.click()
			await page.waitForTimeout(1_000)
		}
		assert.equal(await entry.isVisible(), true, 'the menu of the frame does not list the table at 390 px')
		await entry.click()
		await waitForText(editor, row, 'the table at 390 px')
		assert.match(editor.url(), /\/project\/default\/editor\/\d+/, `the table was not opened at 390 px: ${editor.url()}`)

		// The users, one of them the file's own, so the list has a row of its own. The
		// list is wider than the frame here, so the rows are read by their ids.
		const user = await signInWithMagicLink('studio390')
		const users = await openSection(pages[3] as typeof pages[number])
		await noSidewaysScroll('the Authentication page at 390 px')
		const usersDeadline = Date.now() + 90_000
		let usersText = ''
		while (Date.now() < usersDeadline) {
			usersText = await users.evaluate(() => document.body?.innerText ?? '')
			if (/[0-9a-f]{8}-[0-9a-f]{4}-/.test(usersText)) break
			await page.waitForTimeout(500)
		}
		assert.match(usersText, /[0-9a-f]{8}-[0-9a-f]{4}-/, `no user is listed at 390 px:\n${usersText.slice(0, 400)}`)
		assert.ok(usersText.includes(user.id), `the user ${user.id} is not in the list:\n${usersText.slice(0, 400)}`)

		// A bucket, and the files inside it.
		const storage = await openSection(pages[4] as typeof pages[number])
		await noSidewaysScroll('the Storage page at 390 px')
		// A bucket's row is a cell of a table that opens the bucket, not a link: the
		// name is what a finger taps.
		const bucketEntry = storage.getByText(bucket, { exact: true }).first()
		await bucketEntry.waitFor({ timeout: 60_000 })
		await bucketEntry.click()
		const bucketDeadline = Date.now() + 90_000
		let bucketText = ''
		while (Date.now() < bucketDeadline) {
			bucketText = await storage.evaluate(() => document.body?.innerText ?? '')
			if (new URL(storage.url()).pathname.includes('/storage/files/buckets/') && bucketText.includes('Edit bucket')) break
			await page.waitForTimeout(500)
		}
		assert.match(storage.url(), /\/storage\/files\/buckets\//, `the bucket was not opened at 390 px: ${storage.url()}`)
		assert.ok(bucketText.includes('Edit bucket'), `the bucket's page is not there at 390 px:\n${bucketText.slice(0, 400)}`)

		// Every one of the seven pages is a page of the console that does not
		// scroll sideways at this width.
		for (const one of pages) {
			await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/${one.page}`)
			await page.waitForSelector('.section-header h1', { timeout: 60_000 })
			await noSidewaysScroll(`${one.page} at 390 px`)
			const box = await page.locator('iframe.studio-iframe').boundingBox()
			assert.ok(box !== null && box.width > 300, `the frame of ${one.page} is ${JSON.stringify(box)} at 390 px`)
		}
	} finally {
		await page.setViewportSize({ width: 1440, height: 900 })
	}
})

test('every page is shot at both widths, and the run reached no host but the console’s and the Studio’s', async () => {
	await signIn()
	// The frame is dark (the proxy sets Studio's theme), so the shot is taken in
	// the scheme the console is dark in too: the two halves of one page.
	await page.emulateMedia({ colorScheme: 'dark' })
	for (const one of pages) {
		for (const width of [1440, 390]) {
			await page.setViewportSize({ width, height: 900 })
			await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/${one.page}`)
			await page.waitForSelector('.section-header h1', { timeout: 60_000 })
			await frameOf(page, one.studio, one.studioTitle)
			await noSidewaysScroll(`${one.page} at ${width} px`)
			await page.screenshot({
				path: join(shots, `${one.page.replaceAll('/', '-')}-${width}-dark.png`),
				fullPage: false,
			})
		}
	}
	await page.setViewportSize({ width: 1440, height: 900 })

	const hosts = new Set(requests.map((url) => new URL(url).host))
	for (const host of hosts) {
		const allowed = `https://${host}` === consoleOrigin || studioHost.test(`https://${host}`)
		assert.ok(allowed, `the run reached ${host}, which is neither the console nor a Studio host`)
	}
	// The console's own pages logged no error. The frame's are Studio's, and the
	// browser's own notices about an answer outside 2xx are the ones this run
	// asked for.
	assert.deepEqual(errors, [], `the console's pages logged errors:\n${errors.join('\n')}`)
	// The browser's own notices about an answer outside 2xx, and a request the
	// browser itself cancelled when a page went away (a sign-out does that).
	const unexpected = notices.filter((notice) => !/status of (401|404|409|500|502)|ERR_NETWORK_CHANGED/.test(notice))
	assert.deepEqual(unexpected, [], `the browser complained about something else:\n${unexpected.join('\n')}`)
	// Studio's own errors are counted apart and written down, so a frame that is
	// broken shows up in the log of the run and not as a silent pass.
	if (frameErrors.length > 0) console.log(`   > ${frameErrors.length} error(s) of Studio itself, in the frames`)
})

// The route over HTTP, the way the application calls it: a ticket per call, and
// the forgery token a write needs.
test('the address of a section is a JSON call that needs the forgery token', async () => {
	const http = new HTTPClient()
	await signInThroughHTTP(http, credentials.email, credentials.password)
	const address = await http.call('POST', `/_console/projects/${projectRef}/studio`, { section: 'database' })
	assert.equal(address.status, 200, `the address answered ${address.status}: ${address.body}`)
	const url = (JSON.parse(address.body) as { url: string }).url
	assert.match(url, studioHost, `the address is ${url}`)
	assert.equal(address.headers.get('cache-control'), 'no-store', 'the address is cacheable')

	// Every call is a ticket of its own: two of them are two addresses.
	const again = await http.call('POST', `/_console/projects/${projectRef}/studio`, { section: 'database' })
	assert.notEqual((JSON.parse(again.body) as { url: string }).url, url, 'two frames were given the same ticket')

	// A call with the session's cookie, the console's origin and no forgery token
	// is refused: another site's page holds neither the token nor the origin.
	const refused = await fetch(`${platform.consoleUrl}/_console/projects/${projectRef}/studio`, {
		method: 'POST',
		headers: {
			'Content-Type': 'application/json',
			Origin: platform.consolePublicUrl,
			Cookie: `sibilla_session=${http.cookie('sibilla_session') ?? ''}`,
		},
		body: JSON.stringify({ section: 'database' }),
	})
	assert.equal(refused.status, 403, `a call without the forgery token answered ${refused.status}`)
})
