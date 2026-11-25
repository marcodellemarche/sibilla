// Milestone 4's exit, in one walk at 1440 and again at 390 px: sign in, create a
// project, open a table, the users, a bucket and the site, change a secret and
// roll a deploy back. The CLI's deploys are the only step outside the console.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type BrowserContext, type Frame, type Page } from 'playwright'
import { countNetworkChanges, ensureChromium, visit } from '../src/browser.ts'
import { cli, privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { consoleCredentials } from '../src/console.ts'
import { e2eRoot, repoRoot } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { createProject, deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

declare const document: any
declare const window: any

type Element = any

const platform = target()
const consoleOrigin = new URL(platform.consoleUrl).origin
const studioHost = new RegExp(`^https://[a-z0-9]{20}\\.studio\\.${platform.domain.replaceAll('.', '\\.')}($|:)`)
const credentials = consoleCredentials()
const shots = join(repoRoot, '.cache', 'console-exit')

// The project this file makes and deletes, and what it puts on it.
const projectName = `exit-${Date.now()}`
const table = 'notes'
const bucket = 'notes-files'
const row = `a row of the exit ${Date.now()}`
const theSecret = `EXIT_SECRET_${Date.now()}`
const secretValue = 'a value the settings page wrote'

let browser: Browser
let context: BrowserContext
let page: Page
let networkChanges: () => number
let projectRef = ''
const requests: string[] = []
const errors: string[] = []
const notices: string[] = []
// pagesSeen is every page of the console this walk opened, so the run can prove
// it left none of them broken and reached the ones the milestone asks for.
const pagesSeen = new Set<string>()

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
		const allowed =
			url.startsWith(consoleOrigin) ||
			studioHost.test(url) ||
			url.startsWith(platform.siteOrigin(projectRef === '' ? 'aaaaaaaaaaaaaaaaaaaa' : projectRef)) ||
			url.startsWith('data:') ||
			url.startsWith('blob:')
		if (allowed) {
			void route.continue()
			return
		}
		void route.abort()
	})
	networkChanges = countNetworkChanges(context)
	page = await context.newPage()
	page.on('console', (message) => {
		if (message.type() !== 'error') return
		const where = message.location().url
		// Studio is a stock application in a frame and what it logs about itself is
		// not the console's: the console's own pages are what this walk checks.
		if (studioHost.test(where) || studioHost.test(page.url())) return
		if (message.text().startsWith('Failed to load resource:')) {
			notices.push(`${page.url()} ${message.text()}`)
			return
		}
		errors.push(`${page.url()} ${message.text()}`)
	})
	page.on('pageerror', (error) => {
		if (studioHost.test(page.url())) return
		errors.push(`${page.url()} ${String(error)}`)
	})
})

after(async () => {
	await browser?.close()
	if (projectRef !== '') {
		await deleteProject(projectRef)
	}
})

// signIn signs the page in through the form and lands on the project list.
async function signIn(): Promise<void> {
	await visit(page, `${platform.consolePublicUrl}/sign-in`)
	const form = page.locator('#email')
	const projects = page.locator('h1:has-text("Projects")')
	await form.or(projects).first().waitFor({ state: 'visible', timeout: 60_000 })
	if (await projects.isVisible()) return
	await page.fill('#email', credentials.email)
	for (;;) {
		const lost = networkChanges()
		await page.fill('#password', credentials.password)
		await page.click('button[type="submit"]')
		await projects.or(page.locator('.notice-danger')).first().waitFor({ timeout: 60_000 })
		if (networkChanges() === lost || (await projects.isVisible())) break
		console.log("   > the host's network changed and the sign-in was lost: sending it again")
	}
	await projects.waitFor({ timeout: 60_000 })
	pagesSeen.add('/projects')
}

// openConsole opens one page of the console and waits for it to be there, and
// remembers it, so the run can say which pages the walk reached.
async function openConsole(path: string, heading: string): Promise<void> {
	await visit(page, `${platform.consolePublicUrl}${path}`)
	await page.waitForSelector(`h1:has-text("${heading}")`, { timeout: 60_000 })
	pagesSeen.add(path)
}

// frameOf waits for the frame of a section to reach its page and name it, again
// when the host's network took its requests away.
async function frameOf(studio: string, title: string): Promise<Frame> {
	const deadline = Date.now() + 180_000
	let seen = { path: '', title: '' }
	let opened = Date.now()
	let settled = networkChanges()
	while (Date.now() < deadline) {
		if (networkChanges() > settled && Date.now() - opened > 8_000) {
			console.log(`   > the host's network changed and the frame lost ${networkChanges() - settled} request(s): reloading it`)
			settled = networkChanges()
			opened = Date.now()
			await page.click('.section-actions button:has-text("Reload")')
		}
		const element = await page.$('iframe.studio-iframe')
		const frame = element === null ? null : await element.contentFrame()
		if (frame !== null) {
			const found = await frame
				.evaluate(() => ({ path: document.location.pathname, title: document.title }))
				.catch(() => ({ path: '', title: '' }))
			seen = found
			if (found.path.startsWith(studio) && found.title.includes(title)) return frame
		}
		await page.waitForTimeout(500)
	}
	throw new Error(`the frame never reached ${studio} (${title}); it says ${JSON.stringify(seen)}`)
}

// untilText waits until a frame shows a text, and fails with what it shows.
async function untilText(frame: Frame, text: string, where: string): Promise<void> {
	const deadline = Date.now() + 120_000
	let seen = ''
	while (Date.now() < deadline) {
		seen = await frame.evaluate(() => document.body?.innerText ?? '').catch(() => '')
		if (seen.includes(text)) return
		await page.waitForTimeout(500)
	}
	throw new Error(`${where} never shows ${JSON.stringify(text)}:\n${seen.slice(0, 500)}`)
}

// noSidewaysScroll fails on the sideways scroll a phone must not have.
async function noSidewaysScroll(where: string): Promise<void> {
	const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	assert.ok(overflow <= 0, `${where} scrolls sideways by ${overflow} px`)
}

// theMenuOpens opens the menu at phone width, where every page starts with it
// folded behind one button.
async function theMenuOpens(width: number): Promise<void> {
	if (width > 768) return
	const toggle = page.locator('.menu-toggle')
	await toggle.waitFor({ state: 'visible', timeout: 30_000 })
	await toggle.click()
	await page.waitForSelector('a.menu-entry', { state: 'visible', timeout: 30_000 })
}

// deployFolder deploys a folder whose index.html carries the marker, and answers
// the deploy's number.
function deployFolder(marker: string): number {
	const folder = privateDirectory('sibilla-e2e-exit-')
	writeFileSync(join(folder, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	const deployed = sibilla(['deploy', folder, '--project', projectRef, '--json'], { signedIn: signedInFor(platform.platformToken()) })
	assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)
	const line = deployed.stdout.split('\n').filter((each) => each.trim().startsWith('{')).at(-1)
	assert.ok(line !== undefined, `sibilla deploy printed no JSON:\n${deployed.output}`)
	return (JSON.parse(line) as { number: number }).number
}

// servedMarker is the marker the site serves at /, which is the live deploy.
async function servedMarker(): Promise<string> {
	const answer = await fetch(`${platform.siteOrigin(projectRef)}/`, { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	const body = await answer.text()
	const match = /<h1>([^<]*)<\/h1>/.exec(body)
	assert.ok(match !== null, `the site answers no page (${answer.status}):\n${body}`)
	return match[1] ?? ''
}

// pushMigrations applies the suite's schema, which makes the table and the
// bucket the walk opens, through the pinned CLI with only a platform token.
function pushMigrations(): void {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-exit-db-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), {
		recursive: true,
		filter: (source) => basename(source) !== '.temp',
	})
	const linked = cli(['link', '--project-ref', projectRef], { token: platform.platformToken(), workdir })
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	const pushed = cli(['db', 'push', '--remote', '--yes'], { token: platform.platformToken(), workdir })
	assert.equal(pushed.status, 0, `db push exited ${pushed.status}:\n${pushed.output}`)
}

// aRow puts a row in the table, the way a person's app would have.
async function aRow(): Promise<void> {
	const answer = await apiRequest(`/v1/projects/${projectRef}/database/query`, platform.platformToken(), {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ query: `insert into public.${table} (owner, body) values (gen_random_uuid(), '${row}')` }),
	})
	assert.ok(answer.ok, `writing a row answered ${answer.status}: ${await answer.text()}`)
}

// theWalk is the milestone's exit, once: every page of it, in the order a person
// would open them.
async function theWalk(width: number): Promise<void> {
	await page.setViewportSize({ width, height: 900 })
	await signIn()

	// The project, in the list, under its own name.
	await page.waitForSelector(`a:has-text("${projectName}")`, { timeout: 60_000 })
	await noSidewaysScroll('the project list')

	// The project's own page, from the list.
	await page.click(`a:has-text("${projectName}")`)
	await page.waitForURL(new RegExp(`/projects/${projectRef}$`), { timeout: 60_000 })
	await page.waitForSelector(`h1:has-text("${projectName}")`, { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}`)
	await noSidewaysScroll('the overview')

	// A table, through the frame of the Database section.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Database")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/database$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/database`)
	const editor = await frameOf('/project/default/editor', 'Table Editor')
	const entry = editor.locator('a[href*="/project/default/editor/"]').filter({ hasText: new RegExp(`^${table}`) }).first()
	if (width > 768) {
		await entry.waitFor({ timeout: 60_000 })
		await entry.click()
	} else {
		// At phone width Studio's menu folds behind its own button, and the table
		// is one tap further.
		const menu = editor.locator('nav button[aria-label="Open menu"]').first()
		const deadline = Date.now() + 60_000
		while (!(await entry.isVisible()) && Date.now() < deadline) {
			if (await menu.isVisible()) await menu.click()
			await page.waitForTimeout(1_000)
		}
		await entry.click()
	}
	await untilText(editor, row, 'the table')
	assert.match(editor.url(), /\/project\/default\/editor\/\d+/, `the table was not opened: ${editor.url()}`)
	await noSidewaysScroll('the Database page')

	// The users.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Authentication")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/authentication$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/authentication`)
	const users = await frameOf('/project/default/auth/users', 'Users')
	await untilText(users, 'Users', 'the users')
	await noSidewaysScroll('the Authentication page')

	// A bucket.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Storage")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/storage$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/storage`)
	const storage = await frameOf('/project/default/storage/files', 'Files')
	const bucketEntry = storage.getByText(bucket, { exact: true }).first()
	await bucketEntry.waitFor({ timeout: 90_000 })
	await bucketEntry.click()
	const opened = Date.now() + 90_000
	while (Date.now() < opened) {
		if ((await storage.evaluate(() => document.body?.innerText ?? '')).includes('Edit bucket')) break
		await page.waitForTimeout(500)
	}
	assert.match(storage.url(), /\/storage\/files\/buckets\//, `the bucket was not opened: ${storage.url()}`)
	await noSidewaysScroll('the Storage page')

	// The site, with its deploys, and the earlier one brought back.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Site")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/site$`), { timeout: 60_000 })
	await page.waitForSelector('h2:has-text("Deploys")', { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/site`)
	await noSidewaysScroll('the Site page')
	const rows = await page.$$eval('table tbody tr', (all: Element[]) =>
		all.map((each) => {
			const cells = [...each.querySelectorAll('td')]
			const button = each.querySelector('td:last-child button')
			return {
				number: Number((cells[0]?.textContent ?? '').trim()),
				live: (cells[1]?.textContent ?? '').trim() === 'live',
				button: button === null ? null : (button.textContent ?? '').trim(),
			}
		}),
	)
	assert.equal(rows.filter((row) => row.live).length, 1, `the page marks ${JSON.stringify(rows)} live, and one deploy is live`)
	const other = rows.find((row) => !row.live && row.button !== null)
	assert.ok(other !== undefined, `the page offers no way back: ${JSON.stringify(rows)}`)
	await page.click(`button:has-text("${other.button}")`)
	await page.waitForSelector('.notice:has-text("is live")', { timeout: 90_000 })
	assert.match((await page.textContent('.notice')) ?? '', new RegExp(`deploy ${other.number} is live`), 'the rollback was not confirmed')
	// The site serves the deploy the page moved to, which is the one the walk did
	// not find live.
	assert.equal(await servedMarker(), `exit ${other.number === 1 ? 'one' : 'two'}`, `the site serves ${await servedMarker()}`)

	// A secret, written on the settings page and read back from the API.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Settings")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/settings$`), { timeout: 60_000 })
	await page.waitForSelector(`h1:has-text("${projectName} settings")`, { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/settings`)
	await noSidewaysScroll('the settings page')
	await page.click('button:has-text("Add secret")')
	await page.waitForSelector('dialog[open]:has-text("Add a secret")', { timeout: 30_000 })
	await page.fill('dialog[open] #secret-name', theSecret)
	await page.fill('dialog[open] #secret-value', secretValue)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('.notice-success:has-text("A function picks it up within seconds")', { timeout: 60_000 })
	await page.waitForSelector(`.secret-list .secret-name:has-text("${theSecret}")`, { timeout: 30_000 })
	const secrets = await apiRequest(`/v1/projects/${projectRef}/secrets`)
	assert.equal(secrets.status, 200, `GET secrets answered ${secrets.status}`)
	const written = ((await secrets.json()) as { name: string }[]).find((secret) => secret.name === theSecret)
	assert.ok(written !== undefined, `${theSecret} is not in the API's list`)
	// The value is nowhere on the page.
	assert.equal((await page.textContent('body'))?.includes(secretValue), false, 'the secret’s value is on the page')
}

test('the milestone’s exit at 1440 px: sign in, a project, a table, the users, a bucket, the site, a secret, a rollback', async () => {
	const keys = await createProject(projectName)
	projectRef = keys.projectRef
	pushMigrations()
	await aRow()
	// Two deploys, so there is one to roll back to.
	deployFolder('exit one')
	deployFolder('exit two')
	assert.equal(await servedMarker(), 'exit two', 'the site does not serve the newest deploy')

	await theWalk(1440)
	await page.screenshot({ path: join(shots, 'settings-1440.png'), fullPage: true })
})

test('the same exit at 390 px, with the menu folded and every page still readable', async () => {
	await theWalk(390)
	await page.screenshot({ path: join(shots, 'settings-390.png'), fullPage: true })
	await page.setViewportSize({ width: 1440, height: 900 })
})

test('the walk left no page of the console broken, and reached no host but the console’s and the project’s', async () => {
	// Every page the milestone names was opened, and the walk reached the eight
	// the exit asks for.
	assert.deepEqual(
		[...pagesSeen].sort(),
		[
			'/projects',
			`/projects/${projectRef}`,
			`/projects/${projectRef}/database`,
			`/projects/${projectRef}/authentication`,
			`/projects/${projectRef}/storage`,
			`/projects/${projectRef}/site`,
			`/projects/${projectRef}/settings`,
		].sort(),
	)
	assert.deepEqual(errors, [], `the console's pages logged errors:\n${errors.join('\n')}`)
	const unexpected = notices.filter((notice) => !/status of (400|401|404)/.test(notice))
	assert.deepEqual(unexpected, [], `the browser complained about something else:\n${unexpected.join('\n')}`)
	for (const url of requests) {
		const allowed =
			url.startsWith(consoleOrigin) ||
			studioHost.test(url) ||
			url.startsWith(platform.siteOrigin(projectRef)) ||
			url.startsWith('data:') ||
			url.startsWith('blob:')
		assert.ok(allowed, `the walk reached ${url}`)
	}
})
