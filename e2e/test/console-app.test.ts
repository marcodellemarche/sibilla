// The console's application in a real browser: signing in, creating a project
// and watching it become healthy, copying the key, Studio in a new tab,
// deleting by typing the name, signing out, and the menu at phone width.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { consoleCredentials } from '../src/console.ts'
import { suiteContext } from '../src/env.ts'
import { repoRoot } from '../src/env.ts'
import { target } from '../src/target.ts'

// The few globals the callbacks a page evaluates touch. The suite compiles
// without the DOM library, and adding it would change every other file's fetch.
declare const document: any
declare const window: any

const platform = target()
const consoleOrigin = new URL(platform.consoleUrl).origin
// The Studio hosts a page may reach: the frame and the tab of the same project.
const studioHost = new RegExp(`^https://[a-z0-9]{20}\\.studio\\.${platform.domain.replaceAll('.', '\\.')}($|:)`)
const shots = join(repoRoot, '.cache', 'console-app')

// The project this file makes and deletes, so two runs never collide.
const projectName = `app-${Date.now()}`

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

// settled waits until a page has read what it shows: the overview says it is
// reading until the project arrives, and a shot of that is a shot of nothing.
async function settled(one: Page): Promise<void> {
	await one.waitForFunction(() => !(document.body?.innerText ?? '').includes('Reading the project'), undefined, { timeout: 30_000 })
	await one.waitForTimeout(250)
}

// navigationCount is how many documents the page loaded: one means it never
// reloaded.
async function navigationCount(one: Page): Promise<number> {
	return await one.evaluate(() => window.performance.getEntriesByType('navigation').length)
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

test('the application creates a project and watches it become healthy', async () => {
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)
	assert.equal(new URL(page.url()).pathname, '/projects', `signing in landed on ${page.url()}`)

	await page.click('button:has-text("New project")')
	await page.waitForSelector('[role="dialog"]')
	await page.fill('#project-name', projectName)
	await page.click('[role="dialog"] button[type="submit"]')

	await page.waitForURL(/\/projects\/[a-z0-9]{20}$/, { timeout: 60_000 })
	projectRef = new URL(page.url()).pathname.split('/').at(-1) ?? ''
	assert.equal(projectRef.length, 20, `the overview is at ${page.url()}`)
	// The overview reads the project first and names it once it has it.
	await page.waitForSelector(`h1:has-text("${projectName}")`)

	// The page polls: the status changes with no reload of its own.
	await page.waitForSelector('.status:has-text("coming up")', { timeout: 60_000 })
	assert.equal(await navigationCount(page), 1, 'the page reloaded instead of polling')
	await page.waitForSelector('.status:has-text("healthy")', { timeout: 20 * 60 * 1000 })
	assert.equal(await navigationCount(page), 1, 'the page reloaded to see the project become healthy')

	// The key is there, it copies, and the button says it did.
	await page.waitForSelector('.copy-value:has-text("sb_publishable_")')
	const row = page.locator('.copy-row', { has: page.locator('.copy-value:text-matches("^sb_publishable_")') })
	await row.locator('button').click()
	await page.waitForSelector('.copy-row button:has-text("Copied")')
	const copied = String(await page.evaluate(() => window.navigator.clipboard.readText()))
	assert.match(copied, /^sb_publishable_/, `the copied value is ${copied}`)
	assert.ok(!copied.includes('sb_secret_'), 'a secret key reached the browser')

	// The commands name the real platform and the real ref.
	const text = await page.textContent('body')
	assert.match(text ?? '', new RegExp(`sibilla link ${projectRef}`), 'the commands do not name the project')
	assert.match(text ?? '', /sibilla login --address https:\/\/[a-z.]+/, 'the commands do not name the platform')
	assert.match(text ?? '', /sibilla deploy \.\/dist/, 'the commands do not show the deploy')
})

test('the menu opens Studio on the policies in a tab of its own', async () => {
	const { email, password } = consoleCredentials()
	await signIn(page, email, password)
	await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}`)
	// The backend opens once the project is healthy, which is what the menu says
	// while it is not.
	await page.waitForSelector('a.menu-entry:has-text("Database")', { timeout: 20 * 60 * 1000 })

	// The menu's Database entry opens Studio in a tab, which is what a person
	// does; the policies page is a section of the console's own route.
	const [fromMenu] = await Promise.all([context.waitForEvent('page'), page.click('a.menu-entry:has-text("Database")')])
	await fromMenu.waitForURL(/\/project\/default\//, { timeout: 120_000 })
	assert.match(fromMenu.url(), studioHost, `the tab is at ${fromMenu.url()}`)
	await fromMenu.close()

	const [policies] = await Promise.all([
		context.waitForEvent('page'),
		page.evaluate((ref) => window.open(`/projects/${ref}/studio?section=policies`, '_blank'), projectRef),
	])
	await policies.waitForURL(/\/project\/default\/database\/policies$/, { timeout: 120_000 })
	assert.match(policies.url(), studioHost, `the policies tab is at ${policies.url()}`)
	await policies.close()
})

test('deleting asks for the name, and a wrong one does nothing', async () => {
	await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}`)
	await page.waitForSelector(`h1:has-text("${projectName}")`)
	await page.click(`button:has-text("Delete ${projectName}")`)
	await page.waitForSelector('[role="dialog"]')
	const submit = page.locator('[role="dialog"] button[type="submit"]')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with nothing typed')
	await page.fill('#confirm-name', 'not the name')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with another name')
	await page.fill('#confirm-name', projectName)
	await submit.click()
	await page.waitForURL(/\/projects$/, { timeout: 60_000 })
	await page.waitForSelector('h1:has-text("Projects")')
})

test('signing out closes the pages', async () => {
	await page.click('button:has-text("Sign out")')
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	await page.goto(`${platform.consolePublicUrl}/projects`)
	await page.waitForURL(/\/sign-in/, { timeout: 30_000 })
	await page.waitForSelector('h1:has-text("Sign in")')
})

test('at 390 px no page scrolls sideways and the menu opens and closes', async () => {
	const { email, password } = consoleCredentials()
	await page.setViewportSize({ width: 390, height: 844 })
	await signIn(page, email, password)

	const one = await aHealthyProject()
	for (const path of ['/projects', `/projects/${one}`, `/projects/${one}/site`, '/access-tokens']) {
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
		{ path: '/sign-in', file: 'sign-in' },
		{ path: '/projects', file: 'projects' },
		{ path: `/projects/${sample}`, file: 'overview' },
		{ path: `/projects/${sample}/site`, file: 'site' },
		{ path: '/access-tokens', file: 'access-tokens' },
		{ path: '/projects/aaaaaaaaaaaaaaaaaaaa', file: 'unknown-project' },
		{ path: '/nowhere', file: 'not-found' },
	]

	for (const one of pages) {
		for (const width of [1440, 390]) {
			for (const scheme of ['dark', 'light'] as const) {
				await page.setViewportSize({ width, height: 900 })
				await page.emulateMedia({ colorScheme: scheme })
				await page.goto(`${platform.consolePublicUrl}${one.path}`)
				await page.waitForSelector('h1')
				await settled(page)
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
	// two of them are the answers this run asked for: the session route's 401 to
	// a page nobody signed in to, and the 404 of a project that is not there.
	assert.ok(refusedSessions > 0, 'no page asked for a session it did not have, so the notices were never checked')
	for (const notice of notices) {
		assert.match(notice, /status of (401|404)/, `the browser complained about something else: ${notice}`)
	}
})
