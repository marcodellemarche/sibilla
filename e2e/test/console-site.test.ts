// The Site and access tokens pages in a real browser: the deploys, the buttons,
// the plaintext once, the dialogs, 390 px. It leaves the newest deploy live.

import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { consoleCredentials } from '../src/console.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

// The few globals the callbacks a page evaluates touch. The suite compiles
// without the DOM library, and adding it would change every other file's fetch.
declare const document: any
declare const window: any
declare const getComputedStyle: any
// The DOM types are not in the suite's own library list, so the callbacks a page
// evaluates name them here.
type Element = any
type HTMLElement = any

const { projectRef } = suiteContext()
const credentials = consoleCredentials()
const platform = target()
// The origins a browser sees, which on a server are the ones with no port.
const consoleOrigin = new URL(platform.consolePublicUrl).origin
const sitePath = `/projects/${projectRef}/site`
const siteOrigin = target().siteOrigin(projectRef)
const siteBrowserOrigin = new URL(target().sitePublicOrigin(projectRef)).origin
const shots = join(repoRoot, '.cache', 'console-app')

let browser: Browser
let context: BrowserContext
let page: Page
const errors: string[] = []
// broken counts the answers this run breaks on purpose, which the browser
// notices like any other.
let broken = 0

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
		if (url.startsWith(consoleOrigin) || url.startsWith(siteBrowserOrigin) || url.startsWith('data:')) {
			void route.continue()
			return
		}
		void route.abort()
	})
	page = await context.newPage()
	// The browser writes a "Failed to load resource" line for every answer outside
	// 2xx: the session route's 401 to a page nobody signed in to and the two 502s
	// the tests break on purpose are all expected.
	page.on('console', (message) => {
		if (message.type() !== 'error') return
		if (message.text().startsWith('Failed to load resource:')) {
			if (/status of (401|502)/.test(message.text())) return
		}
		errors.push(`${page.url()} ${message.text()}`)
	})
	page.on('pageerror', (error) => errors.push(`${page.url()} ${String(error)}`))
})

after(async () => {
	await browser?.close()
	assert.deepEqual(errors, [], `the page logged errors:\n${errors.join('\n')}`)
	// The answers this run breaks on purpose are the two its tests name, and the
	// browser's notices about them are the ones the console error check allows.
	assert.equal(broken, 2, `the run broke ${broken} answers, and the count is written for two`)
})

// deployFolder writes a folder whose index.html carries the marker, which is how
// a test tells which deploy the site serves, and deploys it with the CLI.
function deployFolder(marker: string): void {
	const folder = privateDirectory('sibilla-e2e-console-site-')
	writeFileSync(join(folder, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	const deployed = sibilla(['deploy', folder, '--project', projectRef], { signedIn: signedInFor(platform.platformToken()) })
	assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)
}

// servedMarker is the marker the site serves at /, which is the deploy that is
// live right now.
async function servedMarker(): Promise<string> {
	const answer = await fetch(`${siteOrigin}/`, { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	const body = await answer.text()
	const match = /<h1>([^<]*)<\/h1>/.exec(body)
	assert.ok(match !== null, `the site does not answer the deploy's page (${answer.status}):\n${body}`)
	return match[1] ?? ''
}

// signIn signs the page in through the form and lands on the project list, or
// finds it already signed in.
async function signIn(one: Page): Promise<void> {
	await one.goto(`${platform.consolePublicUrl}/sign-in`)
	const form = one.locator('#email')
	const projects = one.locator('h1:has-text("Projects")')
	await form.or(projects).first().waitFor()
	if (await projects.isVisible()) return
	await one.fill('#email', credentials.email)
	await one.fill('#password', credentials.password)
	await one.click('button[type="submit"]')
	await one.waitForSelector('h1:has-text("Projects")')
}

// rowsOf is the deploys the page lists, newest first, with the state and the
// button each one carries.
async function rowsOf(one: Page): Promise<{ number: number; live: boolean; button: string | null }[]> {
	await one.waitForSelector('table tbody tr, .empty', { timeout: 30_000 })
	return await one.evaluate(() =>
		[...document.querySelectorAll('table tbody tr')].map((row: Element) => {
			const cells = [...row.querySelectorAll('td')]
			const button = row.querySelector('td:last-child button') as HTMLElement | null
			return {
				number: Number((cells[0]?.textContent ?? '').trim()),
				live: (cells[1]?.textContent ?? '').trim() === 'live',
				button: button === null ? null : (button.textContent ?? '').trim(),
			}
		}),
	)
}

// liveOnPage is what the page says about the deploy that is serving.
async function liveOnPage(one: Page): Promise<string> {
	return await one.evaluate(() => {
		const lines = [...document.querySelectorAll('.site-facts p')]
		const live = lines.find((line: Element) => (line.textContent ?? '').includes('deploy'))
		return (live?.textContent ?? '').trim()
	})
}

// roll presses a row's button and waits for the page to say what came of it.
async function roll(one: Page, label: string): Promise<string> {
	await one.click(`button:has-text("${label}")`)
	await one.waitForSelector('.notice', { timeout: 60_000 })
	return (await one.textContent('.notice')) ?? ''
}

test('the page lists the deploys the CLI made and says which one is live', async () => {
	// Two deploys of its own, so the numbers do not depend on the files before
	// this one.
	deployFolder('console-site one')
	deployFolder('console-site two')

	await signIn(page)
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	await page.waitForSelector('h1:has-text("' + suiteContext().projectName + '")', { timeout: 60_000 })
	assert.equal(await page.title(), `Site of ${suiteContext().projectName} · Sibilla`, 'the tab does not name the page and the project')
	// The menu's own entry is marked current, which is the browser's job to say.
	assert.equal(
		await page.locator('.menu-entry[aria-current="page"]').textContent(),
		'Site',
		'the Site entry of the menu is not marked current',
	)
	assert.equal(await page.locator('.menu-entry[aria-current="page"]').count(), 1, 'more than one entry is marked current')

	const rows = await rowsOf(page)
	assert.ok(rows.length >= 2, `the page lists ${JSON.stringify(rows)}, want at least two deploys`)
	const newest = Math.max(...rows.map((row) => row.number))
	const earlier = newest - 1
	assert.ok(
		rows.some((row) => row.number === earlier),
		`the page does not list deploy ${earlier}`,
	)
	// The CLI's last deploy is live already, and the page says so.
	assert.deepEqual(
		rows.filter((row) => row.live).map((row) => row.number),
		[newest],
		`the page marks ${JSON.stringify(rows.filter((row) => row.live))} live, and the CLI last deployed ${newest}`,
	)
	assert.equal(await servedMarker(), 'console-site two', 'the site does not serve the newest deploy')
	assert.match(await liveOnPage(page), new RegExp(`deploy ${newest}\\b`), 'the Live row does not name the deploy that is live')

	// Each row names who deployed it, the time as the overview shows it, and the
	// button its number earns.
	const body = (await page.textContent('body')) ?? ''
	assert.match(body, new RegExp(credentials.email.replace(/[.+]/g, '\\$&')), 'the page does not name who deployed')
	assert.match(body, /just now|minutes? ago|hours? ago|days? ago/, 'the page does not show a deploy in relative time')
	assert.equal(rows.find((row) => row.number === newest)?.button, null, 'the live row has a button of its own')
	assert.equal(
		rows.find((row) => row.number === earlier)?.button,
		`Roll back to deploy ${earlier}`,
		`the earlier row's button reads ${rows.find((row) => row.number === earlier)?.button}`,
	)
	// The UTC time is there for a screen reader and a hover, and the address is a
	// link while something is live.
	const titles = await page.evaluate(() =>
		[...document.querySelectorAll('time')].map((time: Element) => time.getAttribute('title')),
	)
	assert.ok(titles.length > 0, 'no deploy carries its UTC time')
	for (const title of titles) assert.match(String(title), /^\d{4}-\d\d-\d\d \d\d:\d\d UTC$/, `a time is titled ${String(title)}`)
	assert.equal(await page.locator(`a[href="${platform.sitePublicOrigin(projectRef)}"]`).count() >= 1, true, 'the address is not a link while something is live')
	assert.equal(await page.locator('a:has-text("Visit site")').count(), 1, 'there is no way to visit the site')

	// A stylesheet of the console answers with no session at all.
	const anonymous = await browser.newContext({ ignoreHTTPSErrors: true })
	const stylesheet = await anonymous.newPage().then((one) => one.goto(`${platform.consoleUrl}/static/tokens.css`))
	assert.equal(stylesheet?.status(), 200, 'the tokens do not answer without a session')
	await anonymous.close()
})

test('the buttons bring an earlier deploy live and back, and the site serves each', async () => {
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	const before = await rowsOf(page)
	const newest = Math.max(...before.map((row) => row.number))
	const earlier = newest - 1

	// The earlier deploy comes live, and the site serves its bytes.
	let notice = await roll(page, `Roll back to deploy ${earlier}`)
	assert.match(notice, new RegExp(`deploy ${earlier} is live`), `the page does not say deploy ${earlier} is live: ${notice}`)
	assert.equal(await servedMarker(), 'console-site one', `the site does not serve deploy ${earlier}`)
	assert.match(await liveOnPage(page), new RegExp(`deploy ${earlier}\\b`), 'the Live row does not name the deploy that is live')
	// A success is a notice and the list read again, in the same page.
	const after = await rowsOf(page)
	assert.deepEqual(after.filter((row) => row.live).map((row) => row.number), [earlier], 'the list still marks the old deploy live')

	// The newer one comes back, by the button the page offers now.
	assert.equal(
		after.find((row) => row.number === newest)?.button,
		`Make deploy ${newest} live`,
		`the newer row's button reads ${after.find((row) => row.number === newest)?.button}`,
	)
	notice = await roll(page, `Make deploy ${newest} live`)
	assert.match(notice, new RegExp(`deploy ${newest} is live`), `the page does not say deploy ${newest} is live: ${notice}`)
	assert.equal(await servedMarker(), 'console-site two', `the site does not serve deploy ${newest} again`)
	assert.deepEqual(
		(await rowsOf(page)).filter((row) => row.live).map((row) => row.number),
		[newest],
		'the list does not mark the newest deploy live again',
	)
})

test('a deploy made while the page is open appears without a reload', async () => {
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	const before = await rowsOf(page)
	const newest = Math.max(...before.map((row) => row.number))
	const navigations = await page.evaluate(() => window.performance.getEntriesByType('navigation').length)

	deployFolder('console-site three')

	// The list is read again every 30 s, so a deploy from a terminal shows up on
	// its own: no reload, no click.
	await page.waitForFunction(
		(number: number) =>
			[...document.querySelectorAll('table tbody tr')].some(
				(row: Element) => Number((row.querySelector('td')?.textContent ?? '').trim()) === number,
			),
		newest + 1,
		{ timeout: 90_000 },
	)
	assert.equal(
		await page.evaluate(() => window.performance.getEntriesByType('navigation').length),
		navigations,
		'the page reloaded instead of reading the list again',
	)
	const rows = await rowsOf(page)
	assert.ok(rows.some((row) => row.number === newest + 1), `the new deploy ${newest + 1} is not listed`)
	// The CLI's deploy is live, so it is the one the page marks and the site serves.
	assert.equal(await servedMarker(), 'console-site three', 'the site does not serve the deploy made from the terminal')
})

test('the list is read again when the tab becomes visible, before its 30 seconds', async () => {
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	const newest = Math.max(...(await rowsOf(page)).map((row) => row.number))
	const show = (state: string): Promise<void> =>
		page.evaluate((now: string) => {
			Object.defineProperty(document, 'visibilityState', { value: now, configurable: true })
			Object.defineProperty(document, 'hidden', { value: now === 'hidden', configurable: true })
			window.dispatchEvent(new window.Event('visibilitychange'))
			document.dispatchEvent(new window.Event('visibilitychange'))
		}, state)
	await show('hidden')
	deployFolder('console-site four')
	await show('visible')
	await page.waitForFunction(
		(number: number) => (document.querySelector('table tbody tr td')?.textContent ?? '').trim() === String(number),
		newest + 1,
		{ timeout: 10_000 },
	)
})

test('a rollback the platform does not confirm says it may have happened, and is not sent twice', async () => {
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	const rows = await rowsOf(page)
	const newest = Math.max(...rows.map((row) => row.number))
	const earlier = newest - 1

	// The platform answers 502 to the rollback: the page says the platform did not
	// confirm it and reads the list again, and the request went out once.
	let sent = 0
	broken++
	// The answer is held, so the buttons are looked at while one is being asked,
	// which is the only moment the rule is about.
	const held: { release: () => void } = { release: () => undefined }
	const answer = new Promise<void>((resolve) => {
		held.release = resolve
	})
	await context.route('**/api/platform/projects/*/site/rollback', async (route) => {
		sent++
		await answer
		void route.fulfill({ status: 502, contentType: 'application/json', body: JSON.stringify({ message: 'the platform is having a bad day' }) })
	})
	try {
		await page.click(`button:has-text("Roll back to deploy ${earlier}")`)
		await page.waitForTimeout(300)
		const enabled = await page.locator('table tbody button:not([disabled])').count()
		assert.equal(enabled, 0, `${enabled} button(s) are still enabled while a rollback is being asked`)
		held.release()
		await page.waitForSelector('.notice', { timeout: 60_000 })
		const notice = (await page.textContent('.notice')) ?? ''
		assert.match(notice, /did not confirm the rollback/, `the page does not say the rollback was not confirmed: ${notice}`)
		assert.match(notice, /may have happened/, 'the notice does not say it may have happened')
		assert.doesNotMatch(notice, /the platform is having a bad day/, 'a 5xx is reported as a plain refusal')
	} finally {
		held.release()
		await context.unroute('**/api/platform/projects/*/site/rollback')
	}
	assert.equal(sent, 1, `the rollback was sent ${sent} time(s)`)
	// And the page is still the list, with a button on every row that is not live.
	assert.ok((await rowsOf(page)).length >= 2, 'the list is gone after a rollback that was not confirmed')
})

test('a background read that fails keeps the list and says the refresh did not happen', async () => {
	await page.goto(`${platform.consolePublicUrl}${sitePath}`)
	const before = await rowsOf(page)
	assert.ok(before.length >= 2, `the page lists ${before.length} deploys before the read is broken`)

	// The next read of the list fails: the page keeps what it has and says the
	// refresh did not happen, with a way to try again.
	broken++
	await context.route('**/api/platform/projects/*/site', (route) =>
		route.fulfill({ status: 502, contentType: 'application/json', body: JSON.stringify({ message: 'the platform is having a bad day' }) }),
	)
	try {
		await page.waitForSelector('.notice-warning:has-text("did not happen")', { timeout: 90_000 })
		assert.match((await page.textContent('.notice-warning')) ?? '', /the platform is having a bad day/, 'the notice is not the API’s message')
		assert.deepEqual(await rowsOf(page), before, 'the list is gone after a read that failed')
		assert.equal(await page.locator('.notice-warning button:has-text("Try again")').count(), 1, 'the notice offers no way to try again')
	} finally {
		await context.unroute('**/api/platform/projects/*/site')
	}
	// With the platform back, the retry reads the list and the notice goes.
	await page.click('.notice-warning button:has-text("Try again")')
	await page.waitForSelector('.notice-warning', { state: 'detached', timeout: 30_000 })
	assert.deepEqual(await rowsOf(page), before, 'the retry changed the list')
})

test('the plaintext of a new token is shown once and is nowhere after coming back', async () => {
	await page.goto(`${platform.consolePublicUrl}/access-tokens`)
	await page.waitForSelector('h1:has-text("Access tokens")')
	assert.equal(await page.title(), 'Access tokens · Sibilla', 'the tab does not name the page')

	const name = `console-site-${Date.now()}`
	await page.click('button:has-text("Create token")')
	await page.waitForSelector('dialog[open]')
	await page.fill('#token-name', name)
	await page.selectOption('#token-expiry', '0')
	await page.click('dialog[open] button[type="submit"]')

	// The notice carries the plaintext, says it is shown once, and copies it.
	await page.waitForSelector('.notice-warning:has-text("shown once")', { timeout: 30_000 })
	const shown = (await page.textContent('.copy-value')) ?? ''
	assert.match(shown, /^sbp_[0-9a-f]{40}$/, `the notice holds ${shown}`)
	assert.match((await page.textContent('.notice-warning')) ?? '', /copy it now, it is shown once/i, 'the notice does not say it is shown once')

	await page.locator('.notice-warning button:has-text("Copy")').click()
	await page.waitForSelector('.notice-warning button:has-text("Copied")')
	const copied = String(await page.evaluate(() => window.navigator.clipboard.readText()))
	assert.equal(copied, shown, 'the button copied something else')

	// It is in this page's state only: not in the query cache, not in storage.
	assert.equal(
		await page.evaluate(() => JSON.stringify(window.sessionStorage) + JSON.stringify(window.localStorage)),
		'{}' + '{}',
		'the plaintext reached browser storage',
	)
	assert.equal(await page.evaluate((token: string) => !JSON.stringify(window.localStorage).includes(token), shown), true)

	// Leaving the page and coming back loses it.
	await page.click('a:has-text("Access tokens")')
	await page.waitForSelector('h1:has-text("Access tokens")')
	await page.goto(`${platform.consolePublicUrl}/projects`)
	await page.waitForSelector('h1:has-text("Projects")')
	await page.goto(`${platform.consolePublicUrl}/access-tokens`)
	await page.waitForSelector('table tbody tr')
	assert.equal(await page.locator('.notice-warning').count(), 0, 'the notice is still there after coming back')
	assert.equal(((await page.textContent('body')) ?? '').includes(shown), false, 'the plaintext is still on the page')

	// "I copied it" forgets it at once, and the token is still in the list.
	await page.click('button:has-text("Create token")')
	await page.waitForSelector('dialog[open]')
	await page.fill('#token-name', `${name}-again`)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('.notice-warning:has-text("shown once")')
	const second = (await page.textContent('.copy-value')) ?? ''
	assert.match(second, /^sbp_/, 'the second notice holds no plaintext')
	await page.click('button:has-text("I copied it")')
	await page.waitForSelector('.notice-warning', { state: 'detached', timeout: 10_000 })
	assert.equal(((await page.textContent('body')) ?? '').includes(second), false, 'the plaintext is still on the page after "I copied it"')

	// The token is in the list, with the way to revoke it.
	const row = page.locator('tr', { hasText: name }).first()
	assert.equal(await row.count(), 1, 'the new token is not in the list')
	assert.equal(await row.locator('button:has-text("Revoke")').count(), 1, 'the token has no way to be revoked')
})

test('revoking asks by a dialog that names the token', async () => {
	await page.goto(`${platform.consolePublicUrl}/access-tokens`)
	await page.waitForSelector('table tbody tr')
	const row = page.locator('tr', { hasText: 'console-site-' }).first()
	const name = ((await row.locator('td').first().textContent()) ?? '').trim()
	await row.locator('button:has-text("Revoke")').click()
	await page.waitForSelector('dialog[open]')
	assert.match((await page.textContent('dialog[open] h2')) ?? '', new RegExp(`Revoke ${name}`), 'the dialog does not name the token')
	assert.match((await page.textContent('dialog[open]')) ?? '', /cannot be undone/, 'the dialog does not say it cannot be undone')
	await page.click('dialog[open] button:has-text("Keep it")')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 10_000 })
	// Nothing happened: the token is still valid.
	assert.match((await page.locator('tr', { hasText: name }).first().textContent()) ?? '', /valid/, 'keeping it revoked the token')

	await page.locator('tr', { hasText: name }).first().locator('button:has-text("Revoke")').click()
	await page.waitForSelector('dialog[open]')
	await page.click(`dialog[open] button:has-text("Revoke ${name}")`)
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })
	await revokedAndHidden(name)
})

// revokedAndHidden waits for a revoked token to leave the list, then shows the
// revoked and expired ones and finds it there, and hides them again.
async function revokedAndHidden(name: string): Promise<void> {
	const row = page.locator('tr', { hasText: name })
	await row.first().waitFor({ state: 'detached', timeout: 30_000 })
	const toggle = page.locator('button.retired-toggle')
	assert.match((await toggle.textContent()) ?? '', /^Show revoked and expired \(\d+\)$/, 'there is no way to show the revoked tokens')
	assert.equal(await toggle.getAttribute('aria-pressed'), 'false')
	await toggle.click()
	await row.first().locator('.status:has-text("revoked")').waitFor({ timeout: 10_000 })
	assert.equal(await row.first().locator('button:has-text("Revoke")').count(), 0, 'a revoked token offers a revoke')
	assert.equal(await toggle.getAttribute('aria-pressed'), 'true')
	await toggle.click()
	await row.first().waitFor({ state: 'detached', timeout: 10_000 })
}

test('a token made on the page signs the CLI in, and the one revoked there stops working', async () => {
	await page.goto(`${platform.consolePublicUrl}/access-tokens`)
	await page.waitForSelector('h1:has-text("Access tokens")')
	const name = `console-cli-${Date.now()}`
	await page.click('button:has-text("Create token")')
	await page.waitForSelector('dialog[open]')
	await page.fill('#token-name', name)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('.notice-warning:has-text("shown once")')
	const plaintext = (await page.textContent('.copy-value')) ?? ''
	assert.match(plaintext, /^sbp_/, `the notice holds ${plaintext}`)

	const signedIn = sibilla(['whoami', '--json'], { signedIn: signedInFor(plaintext) })
	assert.equal(signedIn.status, 0, `whoami with the new token exited ${signedIn.status}:\n${signedIn.output}`)
	assert.match(signedIn.stdout, new RegExp(credentials.email.replace(/[.+]/g, '\\$&')), `whoami answers ${signedIn.stdout}`)

	// Revoked on the page, the same token is refused.
	await page.click('button:has-text("I copied it")')
	await page.locator('tr', { hasText: name }).first().locator('button:has-text("Revoke")').click()
	await page.waitForSelector('dialog[open]')
	await page.click(`dialog[open] button:has-text("Revoke ${name}")`)
	await revokedAndHidden(name)

	const refused = sibilla(['whoami', '--json'], { signedIn: signedInFor(plaintext) })
	assert.notEqual(refused.status, 0, `whoami still accepts the revoked token:\n${refused.output}`)
	assert.match(refused.output, /refused the access token/, `the failure is not the platform refusing:\n${refused.output}`)
})

test('the Domains card holds a long domain and its record without scrolling sideways, at 1440 and 390 px', async () => {
	// The list is the page's own answer, made up here: the card's layout is what is
	// checked, with the longest host a DNS name allows a label of.
	const host = `${'a'.repeat(63)}.${'b'.repeat(40)}.example.test`
	const route = `**/api/platform/projects/${projectRef}/site/domains`
	await context.route(route, (request) =>
		request.fulfill({
			status: 200,
			contentType: 'application/json',
			body: JSON.stringify({
				domains: [
					{ host, url: `https://${host}`, state: 'ready', reason: '', created_at: new Date().toISOString(), dns: { type: 'CNAME', name: host, value: `${projectRef}.site.${platform.domain}` } },
					{ host: `w.${host}`, url: `https://w.${host}`, state: 'waiting', reason: '', created_at: new Date().toISOString(), dns: { type: 'CNAME', name: `w.${host}`, value: `${projectRef}.site.${platform.domain}` } },
				],
			}),
		}),
	)
	try {
		for (const width of [1440, 390]) {
			await page.setViewportSize({ width, height: 900 })
			await page.goto(`${platform.consolePublicUrl}/projects/${projectRef}/site`)
			const card = page.locator('section.card:has(h2:has-text("Domains"))')
			await card.locator('.domain-list li').nth(1).waitFor({ timeout: 60_000 })
			// Nothing in the card reaches past its edge, and nothing in it is a box that
			// scrolls sideways; text clipped for a screen reader is neither.
			const sizes = await card.evaluate((element: any) => {
				const edge = element.getBoundingClientRect().right
				const inside = [...element.querySelectorAll('*')]
				const past = inside.map((one: any) => Math.round(one.getBoundingClientRect().right - edge))
				const scrolling = inside
					.filter((one: any) => ['auto', 'scroll'].includes(getComputedStyle(one).overflowX))
					.map((one: any) => one.scrollWidth - one.clientWidth)
				return {
					card: element.scrollWidth - element.clientWidth,
					past: Math.max(0, ...past),
					scrolling: Math.max(0, ...scrolling),
					page: document.documentElement.scrollWidth - window.innerWidth,
				}
			})
			assert.ok(
				sizes.card <= 0 && sizes.past <= 0 && sizes.scrolling <= 0 && sizes.page <= 0,
				`the Domains card scrolls sideways at ${width} px: ${JSON.stringify(sizes)}`,
			)
			// The sign-in hint is said once, however many domains are ready, and leads to Settings.
			assert.equal(await card.locator('a:has-text("sign-in addresses")').count(), 1)
			assert.equal(await card.locator('.dns-value').first().textContent(), `${projectRef}.site.${platform.domain}`)
			await page.screenshot({ path: join(shots, `site-domains-${width}.png`), fullPage: true })
		}
	} finally {
		await context.unroute(route)
		await page.setViewportSize({ width: 1440, height: 900 })
	}
})

test('at 390 px neither page scrolls sideways, and every page is titled', async () => {
	await page.setViewportSize({ width: 390, height: 844 })
	for (const [path, title] of [
		[sitePath, `Site of ${suiteContext().projectName} · Sibilla`],
		['/access-tokens', 'Access tokens · Sibilla'],
	]) {
		await page.goto(`${platform.consolePublicUrl}${path}`)
		await page.waitForSelector('h1', { timeout: 60_000 })
		await page.waitForTimeout(500)
		const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
		assert.ok(overflow <= 0, `${path} scrolls sideways by ${overflow} px at 390 px`)
		assert.equal(await page.title(), title, `${path} has the title ${await page.title()}`)
	}
	await page.setViewportSize({ width: 1440, height: 900 })
})

test('both pages are shot at both widths and both schemes', async () => {
	await page.setViewportSize({ width: 1440, height: 900 })
	for (const [path, file] of [
		[sitePath, 'site'],
		['/access-tokens', 'access-tokens'],
	]) {
		for (const width of [1440, 390]) {
			for (const scheme of ['dark', 'light'] as const) {
				await page.setViewportSize({ width, height: 900 })
				await page.emulateMedia({ colorScheme: scheme })
				await page.goto(`${platform.consolePublicUrl}${path}`)
				await page.waitForSelector('h1', { timeout: 60_000 })
				await page.waitForTimeout(500)
				await page.screenshot({ path: join(shots, `${file}-${width}-${scheme}.png`), fullPage: true })
			}
		}
	}
	await page.emulateMedia({ colorScheme: 'dark' })
	await page.setViewportSize({ width: 1440, height: 900 })
})
