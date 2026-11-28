// The console's application in a real browser: signing in, creating a project
// and watching it become healthy, copying the key, every backend entry of the
// menu, deleting by typing the name, signing out, the menu at phone width, the
// titles, the dialog's focus, and the pages the server renders being reached.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { Browser as ConsoleClient, consoleCredentials } from '../src/console.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

// The few globals the callbacks a page evaluates touch. The suite compiles
// without the DOM library, and adding it would change every other file's fetch.
declare const document: any
declare const window: any
declare const MutationObserver: any

const platform = target()
// A browser follows the addresses the platform prints, which on a server carry
// no port: the suite reaches the same hosts on 18443 instead.
const consoleOrigin = new URL(platform.consolePublicUrl).origin
// The Studio hosts a page may reach: the frame and the tab of the same project.
// A Studio host, with whatever follows it: a port on the local environment, the
// path alone on a server, whose printed addresses carry no port.
const studioHost = new RegExp(`^https://[a-z0-9]{20}\\.studio\\.${platform.domain.replaceAll('.', '\\.')}($|[:/])`)
const shots = join(repoRoot, '.cache', 'console-app')

// The project this file makes and deletes, so two runs never collide.
const projectName = `app-${Date.now()}`

// The page of the console each backend entry of the menu opens, by its label.
// Every entry is a route now: the section itself is checked in
// e2e/test/console-studio.test.ts.
const backendEntries: { label: string; page: string }[] = [
	{ label: 'Database', page: 'database' },
	{ label: 'Authentication', page: 'authentication' },
	{ label: 'Mail', page: 'mail' },
	{ label: 'Storage', page: 'storage' },
	{ label: 'Functions', page: 'functions' },
	{ label: 'Realtime', page: 'realtime' },
]

let browser: Browser
let context: BrowserContext
let page: Page
let projectRef = ''
const requests: string[] = []
const errors: string[] = []
// notices are the browser's own "Failed to load resource" lines, which it writes
// for any answer outside 2xx: the session route answers 401 to a page nobody
// signed in to, so those are expected and counted apart from the page's errors.
const notices: string[] = []
let refusedSessions = 0
// broken counts the answers this run broke on purpose, which the browser notices
// like any other: the failed poll, the refused sign-out and the unreachable
// console of the tests below.
let broken = 0
// bodies is every answer the browser read, so the run can prove no access token
// and no secret key is in one.
const bodies: string[] = []

before(async () => {
	ensureChromium()
	browser = await chromium.launch({ args: platform.browserArgs })
	context = await browser.newContext({
		ignoreHTTPSErrors: true,
		viewport: { width: 1440, height: 900 },
		permissions: ['clipboard-read', 'clipboard-write'],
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
	context.on('page', watch)
	context.on('response', (response) => {
		if (response.status() === 401 && response.url().endsWith('/_console/session')) refusedSessions++
		// Only the console's own answers: an asset is a file of ours and holds no
		// secret, and Studio's pages are not the console's to vouch for.
		if (!response.url().startsWith(consoleOrigin) || response.url().includes('/assets/')) return
		void response
			.text()
			.then((body) => bodies.push(`${response.url()} ${body}`))
			.catch(() => undefined)
	})
	page = await context.newPage()
	watch(page)
	mkdirSync(shots, { recursive: true })
})

after(async () => {
	await browser?.close()
})

// watch records what a page says went wrong: its own errors, and the browser's
// notices about an answer outside 2xx, which are counted apart.
function watch(one: Page): void {
	one.on('console', (message) => {
		if (message.type() !== 'error') return
		// Studio is a stock application in a tab of its own: what it logs about
		// itself is not the console's, and the console's pages are what this
		// checks.
		if (studioHost.test(one.url())) return
		const text = `${one.url()} ${message.text()}`
		if (message.text().startsWith('Failed to load resource:')) notices.push(text)
		else errors.push(text)
	})
	one.on('pageerror', (error) => {
		if (studioHost.test(one.url())) return
		errors.push(`${one.url()} ${String(error)}`)
	})
}

// noSidewaysScroll fails on the sideways scroll a phone must not have.
async function noSidewaysScroll(one: Page, where: string): Promise<void> {
	const overflow = await one.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	assert.ok(overflow <= 0, `${where} scrolls sideways by ${overflow} px`)
}

// shownText is every line of text the page shows, in order: a paragraph the page
// should not need would be one more line.
async function shownText(one: Page): Promise<string[]> {
	const text: string = await one.evaluate(() => document.body.innerText)
	return text
		.split('\n')
		.map((line) => line.trim())
		.filter((line) => line !== '')
}

// aHealthyProject is the suite's own project, which lives for the whole run: the
// one this file made is deleted before the shots.
async function aHealthyProject(): Promise<string> {
	const answer = await fetch(`${platform.apiUrl}/v1/projects`, {
		headers: { Authorization: `Bearer ${platform.platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	const listed = (await answer.json()) as { ref: string; status: string }[]
	const healthy = listed.find((project) => project.status === 'ACTIVE_HEALTHY')
	assert.ok(healthy !== undefined, `the suite has no healthy project to open:\n${JSON.stringify(listed)}`)
	return healthy.ref
}

// settled waits until a page has read what it shows: a page holds blanks in
// place of what it is still reading, and a shot of that is a shot of nothing.
async function settled(one: Page): Promise<void> {
	await one.waitForFunction(() => document.querySelector('.skeleton') === null, undefined, { timeout: 30_000 })
	await one.waitForTimeout(250)
}

// markRoute leaves a value on the document, so a later step can tell the same
// document from a new one: a route keeps it, a reload loses it.
async function markRoute(one: Page, value: string): Promise<void> {
	await one.evaluate((mark: string) => {
		window.__route = mark
	}, value)
}

// sameDocument says the page is still the one that was marked.
async function sameDocument(one: Page, value: string): Promise<boolean> {
	return await one.evaluate((mark: string) => window.__route === mark, value)
}

// navigationCount is how many documents the page loaded: one means it never
// reloaded.
async function navigationCount(one: Page): Promise<number> {
	return await one.evaluate(() => window.performance.getEntriesByType('navigation').length)
}

// title is the browser tab's title of a page once it has one.
async function title(one: Page): Promise<string> {
	await one.waitForFunction(() => document.title !== '' && document.title !== 'Sibilla', undefined, { timeout: 30_000 })
	return await one.title()
}

// signIn signs a page in through the form and lands on the project list, or
// finds it already signed in, which is where a session left by an earlier test
// sends it.
async function signIn(one: Page, email: string, password: string): Promise<void> {
	await one.goto(`${platform.consolePublicUrl}/sign-in`)
	const form = one.locator('#email')
	const projects = one.locator('h1:has-text("Projects")')
	await form.or(projects).first().waitFor()
	if (await projects.isVisible()) return
	await one.fill('#email', email)
	await one.fill('#password', password)
	await one.click('button[type="submit"]')
	await one.waitForSelector('h1:has-text("Projects")')
}

test('a wrong password is the API’s message, the email kept and the password emptied', async () => {
	const { email } = consoleCredentials()
	await page.goto(`${platform.consolePublicUrl}/sign-in`)
	await page.waitForSelector('h1:has-text("Sign in")')
	await page.fill('#email', email)
	await page.fill('#password', 'definitely not the password')
	await page.click('button[type="submit"]')
	await page.waitForSelector('.notice-danger')
	assert.match((await page.textContent('.notice-danger')) ?? '', /the email or the password is not correct/)
	assert.equal(await page.inputValue('#email'), email, 'the email is not kept')
	assert.equal(await page.inputValue('#password'), '', 'the password is not emptied')
})

test('the sign-in page holds labels and data only, with or without a refusal', async () => {
	const { email } = consoleCredentials()
	await page.goto(`${platform.consolePublicUrl}/sign-in`)
	await page.waitForSelector('h1:has-text("Sign in")')
	assert.deepEqual(await shownText(page), ['Sibilla', 'Sign in', 'Email', 'Password', 'Sign in'])
	await page.fill('#email', email)
	await page.fill('#password', 'definitely not the password')
	await page.click('button[type="submit"]')
	await page.waitForSelector('.notice-danger')
	const refusal = ((await page.textContent('.notice-danger')) ?? '').trim()
	assert.deepEqual(await shownText(page), ['Sibilla', 'Sign in', refusal, 'Email', 'Password', 'Sign in'])
})

test('a locked email is refused on the form with the minutes left', async () => {
	const locked = `form-locked-${Date.now()}@sibilla.localhost`
	const client = new ConsoleClient()
	for (let attempt = 1; attempt <= 5; attempt++) {
		await client.call('POST', '/_console/sign-in', { email: locked, password: 'not the password' })
	}
	await page.goto(`${platform.consolePublicUrl}/sign-in`)
	await page.waitForSelector('h1:has-text("Sign in")')
	await page.fill('#email', locked)
	await page.fill('#password', 'not the password')
	await page.click('button[type="submit"]')
	await page.waitForSelector('.notice-danger:has-text("try again in")')
	assert.match((await page.textContent('.notice-danger')) ?? '', /too many failed sign-ins for this email: try again in 15 minutes/)
})

test('the application creates a project and watches it become healthy', async () => {
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)
	assert.equal(new URL(page.url()).pathname, '/projects', `signing in landed on ${page.url()}`)
	assert.equal(await title(page), 'Projects · Sibilla', 'the project list has no title of its own')

	await page.click('button:has-text("New project")')
	await page.waitForSelector('dialog[open]')
	await page.fill('#project-name', projectName)
	await page.click('dialog[open] button[type="submit"]')

	await page.waitForURL(/\/projects\/[a-z0-9]{20}$/, { timeout: 60_000 })
	projectRef = new URL(page.url()).pathname.split('/').at(-1) ?? ''
	assert.equal(projectRef.length, 20, `the overview is at ${page.url()}`)
	// The overview reads the project first and names it once it has it.
	await page.waitForSelector(`h1:has-text("${projectName}")`)
	assert.equal(await title(page), `${projectName} · Sibilla`, 'the overview has no title of its own')

	// The page polls: the status changes with no reload of its own, and the
	// menu's backend entry turns from a disabled span into a link with it,
	// because both read the same query.
	await page.waitForSelector('.status:has-text("coming up")', { timeout: 60_000 })
	assert.equal(await page.locator('span.menu-entry:has-text("Database")').count(), 1, 'the menu is not disabled while the project comes up')
	assert.equal(await navigationCount(page), 1, 'the page reloaded instead of polling')
	await page.waitForSelector('.status:has-text("healthy")', { timeout: 20 * 60 * 1000 })
	assert.equal(await navigationCount(page), 1, 'the page reloaded to see the project become healthy')
	await page.waitForSelector('a.menu-entry:has-text("Database")', { timeout: 10_000 })
	assert.equal(await page.locator('span.menu-entry:has-text("Database")').count(), 0, 'the menu is still disabled after the project became healthy')

	// The key is there, it copies, and the button says it did.
	await page.waitForSelector('#publishable-key[value^="sb_publishable_"]')
	await page.locator('.connect-field:has(#publishable-key) button:has-text("Copy")').click()
	await page.waitForSelector('.connect-field:has(#publishable-key) button:has-text("Copied")')
	const copied = String(await page.evaluate(() => window.navigator.clipboard.readText()))
	assert.match(copied, /^sb_publishable_/, `the copied value is ${copied}`)
	assert.ok(!copied.includes('sb_secret_'), 'a secret key reached the browser')

	// The commands name the real ref, and the push names its remote.
	const text = await page.textContent('body')
	assert.match(text ?? '', new RegExp(`sibilla link ${projectRef}`), 'the commands do not name the project')
	assert.match(text ?? '', /sibilla db push --remote/, 'the push does not name its remote')
	assert.match(text ?? '', /sibilla deploy \.\/dist/, 'the commands do not show the deploy')
	// The login is on the project list, where a machine is signed in once.
	assert.ok(!(text ?? '').includes('sibilla login'), 'the overview repeats the login command')
})

test('every backend entry of the menu opens its own page of the console', async () => {
	await markRoute(page, 'the menu')
	for (const entry of backendEntries) {
		await page.click(`a.menu-entry:has-text("${entry.label}")`)
		await page.waitForURL(new RegExp(`/projects/${projectRef}/${entry.page}$`), { timeout: 60_000 })
		// The router moves the address before it renders the page: the heading
		// read right then can still be the last page's.
		await page
			.waitForFunction(
				(label) => document.querySelector('.project-header-page')?.textContent === label,
				entry.label,
				{ timeout: 60_000 },
			)
			.catch(() => undefined)
		assert.equal(
			(await page.textContent('.project-header-page')) ?? '',
			entry.label,
			`the ${entry.label} entry landed on a page called ${await page.textContent('.project-header-page')}`,
		)
		assert.equal(await sameDocument(page, 'the menu'), true, `the ${entry.label} entry was a full navigation`)
	}
	// Back on the overview, which is where the tests after this one are.
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForSelector(`h1:has-text("${projectName}")`)
})

test('every page of the console is a route, so a link reaches it without a reload', async () => {
	// The router owns every address now: the Site page and the access tokens page
	// are pages of the application, and reaching one is a route, not a reload.
	const allDeploys = page.locator('a:has-text("All deploys")')
	assert.equal(await allDeploys.count(), 1, 'the overview has no link to the deploys')
	await markRoute(page, 'a route')
	await allDeploys.click()
	await page.waitForURL(/\/projects\/[a-z0-9]{20}\/site$/, { timeout: 60_000 })
	await page.waitForSelector('h2:has-text("Deploys")', { timeout: 30_000 })
	assert.equal(await sameDocument(page, 'a route'), true, 'the Site page was a full navigation instead of a route')

	// The menu's own entry, which is a link of the router too.
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForSelector(`h1:has-text("${projectName}")`)
	await page.click('.menu-entry:has-text("Site")')
	await page.waitForSelector('h2:has-text("Deploys")', { timeout: 30_000 })
	assert.equal(await sameDocument(page, 'a route'), true, 'the Site entry was a full navigation')

	// The access tokens page, from the sidebar's account block.
	await page.click('.sidebar-account a:has-text("Access tokens")')
	await page.waitForURL(/\/access-tokens$/, { timeout: 60_000 })
	await page.waitForSelector('h1:has-text("Access tokens")', { timeout: 30_000 })
	assert.equal(await sameDocument(page, 'a route'), true, 'the access tokens page was a full navigation')
	await page.goBack()
	await page.waitForSelector('h2:has-text("Deploys")', { timeout: 30_000 })
	await page.goBack()
	await page.waitForSelector(`h1:has-text("${projectName}")`)
})

test('the switcher is a menu of ours, driven by the keyboard, and switching never shows a ref as the title', async () => {
	const other = await aHealthyProject()
	const answer = await fetch(`${platform.apiUrl}/v1/projects/${other}`, {
		headers: { Authorization: `Bearer ${platform.platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	const otherName = ((await answer.json()) as { name: string }).name
	await page.click('.menu-entry:has-text("Settings")')
	await page.waitForSelector(`h1:has-text("${projectName} settings")`, { timeout: 30_000 })
	assert.equal(await page.locator('.sidebar select').count(), 0, 'the switcher is still the browser’s select')
	const before = await page.locator('.project-header').boundingBox()

	// Everything the header and the switcher say from here on, at every change.
	await page.evaluate(() => {
		window.__said = []
		const note = (): void => {
			window.__said.push(document.querySelector('h1')?.textContent ?? '', document.querySelector('.switcher-name')?.textContent ?? '')
		}
		window.__watch = new MutationObserver(note)
		window.__watch.observe(document.body, { subtree: true, childList: true, characterData: true })
	})

	// The keyboard alone: open with the down arrow on the current project, walk
	// to the other one, take it with Enter.
	await page.focus('.switcher-face')
	await page.keyboard.press('ArrowDown')
	await page.waitForSelector('[role="menu"][aria-label="Projects"]')
	assert.equal(await page.getAttribute('.switcher-face', 'aria-expanded'), 'true')
	assert.equal(
		await page.evaluate(() => document.activeElement?.getAttribute('aria-checked') ?? ''),
		'true',
		'the menu opened without the focus on the current project',
	)
	await page.keyboard.press('Escape')
	await page.waitForSelector('[role="menu"]', { state: 'detached' })
	assert.equal(await page.evaluate(() => document.activeElement?.classList.contains('switcher-face') ?? false), true, 'Escape did not give the focus back')
	await page.keyboard.press('ArrowDown')
	for (let step = 0; step < 50; step++) {
		const focused = await page.evaluate(() => document.activeElement?.textContent ?? '')
		if (focused.includes(otherName)) break
		await page.keyboard.press('ArrowDown')
	}
	await page.keyboard.press('Enter')
	await page.waitForURL(new RegExp(`/projects/${other}/settings$`), { timeout: 30_000 })
	await page.waitForSelector(`h1:has-text("${otherName}")`, { timeout: 30_000 })
	await page.waitForTimeout(1000)

	const said = (await page.evaluate(() => {
		window.__watch.disconnect()
		return window.__said
	})) as string[]
	const refShown = said.filter((text) => /[a-z0-9]{20}/.test(text) && !text.includes(otherName) && !text.includes(projectName))
	assert.deepEqual(refShown, [], 'a ref was the title or the switcher while switching')
	assert.equal(said.some((text) => /Reading the project/.test(text)), false, 'the page said it was reading instead of keeping its frame')
	const after = await page.locator('.project-header').boundingBox()
	assert.ok(before !== null && after !== null)
	assert.ok(Math.abs(before.y - after.y) < 1 && Math.abs(before.x - after.x) < 1, `the header moved from ${JSON.stringify(before)} to ${JSON.stringify(after)}`)

	await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}`)
	await page.waitForSelector(`h1:has-text("${projectName}")`, { timeout: 30_000 })
})

test('the delete dialog keeps the focus it was given while the page polls', async () => {
	// The delete is on the settings page, and a route reaches it without a reload.
	await page.click('.menu-entry:has-text("Settings")')
	await page.waitForSelector(`h1:has-text("${projectName} settings")`, { timeout: 30_000 })
	await page.click(`button:has-text("Delete ${projectName}")`)
	await page.waitForSelector('dialog[open]')
	// The second button of the dialog takes the focus; two polls of the page
	// behind it must not take it away again.
	await page.focus('dialog[open] button[type="submit"]')
	const before = await page.evaluate(() => document.activeElement?.textContent ?? '')
	await page.waitForTimeout(7000)
	const after = await page.evaluate(() => document.activeElement?.textContent ?? '')
	assert.equal(after, before, `the focus moved from ${before} to ${after} while the page polled`)
	assert.equal(await page.evaluate(() => document.querySelector('dialog')?.matches(':modal') ?? false), true, 'the dialog is not modal')

	// Escape closes it, and the focus goes back to the button that opened it.
	await page.keyboard.press('Escape')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 10_000 })
	const back = await page.evaluate(() => document.activeElement?.textContent ?? '')
	assert.match(back, new RegExp(`Delete ${projectName}`), `the focus went to ${back} instead of the button that opened the dialog`)
})

test('deleting asks for the name, and a wrong one does nothing', async () => {
	await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}/settings`)
	await page.waitForSelector(`h1:has-text("${projectName} settings")`, { timeout: 30_000 })
	await page.click(`button:has-text("Delete ${projectName}")`)
	await page.waitForSelector('dialog[open]')
	const submit = page.locator('dialog[open] button[type="submit"]')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with nothing typed')
	await page.fill('#confirm-name', 'not the name')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with another name')
	await page.fill('#confirm-name', projectName)
	await submit.click()
	await page.waitForURL(/\/projects$/, { timeout: 60_000 })
	await page.waitForSelector('h1:has-text("Projects")')
	// The API still answers the project while its stack goes, and the console
	// shows it nowhere: not in the list, not in the switcher, not on its pages.
	const answered = await fetch(`${platform.apiUrl}/v1/projects/${projectRef}`, {
		headers: { Authorization: `Bearer ${platform.platformToken()}` },
	})
	const going = answered.status === 200 ? ((await answered.json()) as { status: string }).status : `${answered.status}`
	assert.equal((await page.textContent('body'))?.includes(projectName), false, `the list shows the deleted project, which the API answers ${going}`)
	await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}`)
	await page.waitForSelector('h1:has-text("No such project")', { timeout: 30_000 })
	const other = await aHealthyProject()
	await page.goto(`${platform.consolePublicUrl}/projects/${other}`)
	await page.click('.switcher-face', { timeout: 30_000 })
	await page.waitForSelector('[role="menu"][aria-label="Projects"]')
	const offered = await page.$$eval('[role="menuitemradio"]', (all: any[]) => all.map((each) => each.textContent ?? ''))
	assert.equal(offered.some((text: string) => text.includes(projectName)), false, `the switcher offers the deleted project, which the API answers ${going}`)
	await page.keyboard.press('Escape')
	if (going !== 'GOING_DOWN') console.log(`# the API answered the deleted project ${going}, not GOING_DOWN: the check ran after it was gone`)
})

test('a ref that is not one is the unknown project page, and no request is sent', async () => {
	const before = requests.filter((url) => url.includes('/api/v1/projects/')).length
	await page.goto(`${platform.consolePublicUrl}/projects/notaref`)
	await page.waitForSelector('h1:has-text("No such project")')
	const after = requests.filter((url) => url.includes('/api/v1/projects/')).length
	assert.equal(after, before, 'a ref that is not one was sent to the API')

	// A project's own address with anything after it is a page that does not
	// exist, not a project that does not.
	const one = await aHealthyProject()
	await page.goto(`${platform.consolePublicUrl}/projects/${one}/nothing-here`)
	await page.waitForSelector('h1:has-text("This page does not exist")')
})

test('signing out closes the pages and forgets what the first person read', async () => {
	// The list carries the account, and it is where a person lands from the
	// not-found page the test before this one ends on.
	await page.goto(`${platform.consolePublicUrl}/projects`)
	await page.waitForSelector('h1:has-text("Projects")')
	await page.click('.site-header button:has-text("Sign out")')
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	await page.goto(`${platform.consolePublicUrl}/projects`)
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	await page.waitForSelector('h1:has-text("Sign in")')

	// The projects of the session that just ended are not in the cache the next
	// person's page reads.
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)
	await page.waitForSelector('h1:has-text("Projects")')
	assert.ok(
		!(await page.textContent('body'))?.includes(projectName),
		'the list still shows the project the deleted session had',
	)
})

test('a sign-in lands on the access tokens page when that is where the person was going', async () => {
	const { email, password } = consoleCredentials()
	// Signed out first: a page of the console sends nobody to the sign-in form.
	await page.goto(`${platform.consolePublicUrl}/projects`)
	await page.waitForSelector('h1:has-text("Projects")')
	await page.click('.site-header button:has-text("Sign out")')
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	await page.goto(`${platform.consolePublicUrl}/access-tokens`)
	await page.waitForURL(/\/sign-in\?next=/, { timeout: 30_000 })
	await page.fill('#email', email)
	await page.fill('#password', password)
	await page.click('button[type="submit"]')
	await page.waitForURL(/\/access-tokens$/, { timeout: 60_000 })
	await page.waitForSelector('h1:has-text("Access tokens")', { timeout: 30_000 })
	assert.equal(await page.locator('button:has-text("Create token")').count(), 1, 'the sign-in did not land on the access tokens page')
})

test('a poll that fails keeps the page and says the refresh did not happen', async () => {
	const one = await aHealthyProject()
	await page.goto(`${platform.consolePublicUrl}/projects/${one}`)
	// The header holds a blank until it knows the project's name.
	await page.waitForSelector('h1 .project-header-project:not(.skeleton)', { timeout: 30_000 })
	const name = (await page.textContent('h1')) ?? ''

	// The next polls of this project fail: the page keeps what it read and says
	// so, with a way to try again, rather than replacing itself with an error.
	broken++
	await context.route(`**/api/v1/projects/${one}`, (route) =>
		route.fulfill({ status: 502, contentType: 'application/json', body: JSON.stringify({ message: 'the platform is having a bad day' }) }),
	)
	try {
		await page.waitForSelector('.notice-warning:has-text("did not happen")', { timeout: 40_000 })
		assert.match((await page.textContent('body')) ?? '', /the platform is having a bad day/, 'the notice is not the API’s message')
		assert.equal(await page.textContent('h1'), name, 'the page lost its project when a poll failed')
		assert.equal(await page.locator('.notice-warning button:has-text("Try again")').count(), 1, 'the notice offers no way to try again')
	} finally {
		await context.unroute(`**/api/v1/projects/${one}`)
	}
})

test('a sign-out the console refuses leaves the person signed in', async () => {
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)
	await page.waitForSelector('h1:has-text("Projects")')

	broken++
	await context.route('**/_console/sign-out', (route) =>
		route.fulfill({ status: 502, contentType: 'application/json', body: JSON.stringify({ message: 'the platform API is not reachable' }) }),
	)
	try {
		await page.click('.site-header button:has-text("Sign out")')
		await page.waitForSelector('.notice-danger:has-text("still signed in")', { timeout: 30_000 })
		assert.match((await page.textContent('body')) ?? '', /still signed in/, 'the page does not say the sign-out did not happen')
		assert.equal(new URL(page.url()).pathname, '/projects', `a refused sign-out landed on ${page.url()}`)
		// The session and its token are still there, which is what the message says.
		await page.reload()
		await page.waitForSelector('h1:has-text("Projects")')
	} finally {
		await context.unroute('**/_console/sign-out')
	}
})

test('a console that cannot be asked says so instead of showing the sign-in form', async () => {
	broken++
	await context.route('**/_console/session', (route) =>
		route.fulfill({ status: 502, contentType: 'application/json', body: JSON.stringify({ message: 'the console is not reachable' }) }),
	)
	try {
		await page.goto(`${platform.consolePublicUrl}/projects`)
		await page.waitForSelector('h1:has-text("The console is not reachable")', { timeout: 30_000 })
		assert.match((await page.textContent('body')) ?? '', /the console is not reachable/, 'the page does not say what is wrong')
		assert.equal(await page.locator('button:has-text("Try again")').count(), 1, 'the page offers no way to try again')
	} finally {
		await context.unroute('**/_console/session')
	}
	// With the console back, the retry lands on the page the person asked for.
	await page.click('button:has-text("Try again")')
	await page.waitForSelector('h1:has-text("Projects")', { timeout: 30_000 })
})

test('at 390 px no page scrolls sideways and the menu opens and closes', async () => {
	const { email, password } = consoleCredentials()
	await page.setViewportSize({ width: 390, height: 844 })
	await signIn(page, email, password)

	const one = await aHealthyProject()
	for (const path of ['/projects', `/projects/${one}`, `/projects/${one}/site`, `/projects/${one}/settings`, `/projects/${one}/mail`, `/projects/${one}/functions`, '/access-tokens']) {
		await page.goto(`${platform.consolePublicUrl}${path}`)
		await page.waitForSelector('h1')
		await noSidewaysScroll(page, `${path} at 390 px`)
	}

	await page.goto(`${platform.consolePublicUrl}/projects/${one}`)
	await page.waitForSelector('h1')
	const toggle = page.locator('.menu-toggle')
	assert.equal(await toggle.isVisible(), true, 'the menu button is not there at 390 px')
	const entries = page.locator('.menu-entry')
	assert.equal(await entries.first().isVisible(), false, 'the menu is open at 390 px without being asked')
	await toggle.click()
	assert.equal(await entries.first().isVisible(), true, 'the menu button does not open the menu')
	for (const height of await entries.evaluateAll((all) => all.map((element) => element.getBoundingClientRect().height))) {
		assert.ok(height >= 44, `a menu entry is ${height} px tall, under the 44 a finger needs`)
	}
	await toggle.click()
	assert.equal(await entries.first().isVisible(), false, 'the menu button does not close the menu')
	await page.setViewportSize({ width: 1440, height: 900 })
})

test('every page is shot at both widths and both schemes, and no page is wider than the screen', async () => {
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)

	const sample = await aHealthyProject()
	const pages = [
		{ path: '/sign-in', file: 'sign-in', title: 'Sign in · Sibilla' },
		{ path: '/projects', file: 'projects', title: 'Projects · Sibilla' },
		{ path: `/projects/${sample}`, file: 'overview', title: null },
		{ path: `/projects/${sample}/site`, file: 'site', title: null },
		{ path: `/projects/${sample}/settings`, file: 'settings', title: null },
		{ path: `/projects/${sample}/mail`, file: 'mail', title: null },
		{ path: `/projects/${sample}/functions`, file: 'functions', title: null },
		{ path: '/access-tokens', file: 'access-tokens', title: null },
		{ path: '/projects/aaaaaaaaaaaaaaaaaaaa', file: 'unknown-project', title: 'No such project · Sibilla' },
		{ path: '/nowhere', file: 'not-found', title: 'Not found · Sibilla' },
	]

	for (const one of pages) {
		// The sign-in page is the one nobody signed in sees: a session sends it on
		// to the projects.
		if (one.path === '/sign-in') {
			await page.goto(`${platform.consolePublicUrl}/projects`)
			await page.waitForSelector('h1:has-text("Projects")')
			await page.click('.site-header button:has-text("Sign out")')
			await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
		} else if (await page.locator('#email').isVisible()) {
			await signIn(page, email, password)
		}
		for (const width of [1440, 390]) {
			for (const scheme of ['dark', 'light'] as const) {
				await page.setViewportSize({ width, height: 900 })
				await page.emulateMedia({ colorScheme: scheme })
				await page.goto(`${platform.consolePublicUrl}${one.path}`)
				await page.waitForSelector('h1')
				await settled(page)
				// Every page has a title of its own.
				const shown = await title(page)
				assert.match(shown, / · Sibilla$/, `${one.path} has the title ${shown}`)
				if (one.title !== null) assert.equal(shown, one.title, `${one.path} has the title ${shown}`)
				await noSidewaysScroll(page, `${one.path} at ${width} px`)
				await page.screenshot({ path: join(shots, `${one.file}-${width}-${scheme}.png`), fullPage: true })
			}
		}
	}
	await page.emulateMedia({ colorScheme: 'dark' })
	await page.setViewportSize({ width: 1440, height: 900 })
})

test('the run reached no host but the console’s and the project’s Studio, and logged no error', async () => {
	writeFileSync(join(shots, 'requests.json'), JSON.stringify(requests, null, 2))
	const hosts = new Set(requests.map((url) => new URL(url).host))
	for (const host of hosts) {
		const allowed = `https://${host}` === consoleOrigin || studioHost.test(`https://${host}`)
		assert.ok(allowed, `the application reached ${host}, which is neither the console nor a Studio host`)
	}
	assert.deepEqual(errors, [], `the pages logged errors:\n${errors.join('\n')}`)
	// Nothing the browser read holds a token of the platform or a project's
	// secret key: the session's own token never leaves the server, and the keys'
	// answer is stripped of the secret one on the way through.
	assert.ok(bodies.length > 10, `only ${bodies.length} answers were read, so the check proves nothing`)
	for (const answer of bodies) {
		for (const secret of [suiteContext().secretKey, 'sbp_', 'sb_secret_']) {
			assert.ok(!answer.includes(secret), `an answer holds ${secret}: ${answer.slice(0, 200)}`)
		}
	}
	// The browser writes a notice of its own for every answer outside 2xx, and
	// they are the answers this run asked for: the session route's 401 to a page
	// nobody signed in to, the 404 of a project that is not there, the 429 of a
	// locked email, and the three failures the last tests break on purpose.
	assert.ok(refusedSessions > 0, 'no page asked for a session it did not have, so the notices were never checked')
	const unexpected = notices.filter((notice) => !/status of (401|404|429|502)/.test(notice))
	assert.deepEqual(unexpected, [], `the browser complained about something else:\n${unexpected.join('\n')}`)
	const refused = notices.filter((notice) => /status of 502/.test(notice))
	assert.ok(refused.length >= 3, `only ${refused.length} of the ${broken} answers this run broke were noticed`)
	assert.equal(broken, 3, `the run broke ${broken} answers, and the count above is written for 3`)
})
