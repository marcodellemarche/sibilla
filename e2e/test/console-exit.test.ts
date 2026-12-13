// Milestone 4's exit, in one walk at 1440 and again at 390 px: sign in, create a
// project, open a table, the users, a bucket and the site, change a secret and
// roll a deploy back. The CLI's deploys are the only step outside the console.
// This is the one file that creates a project in the console and watches it
// come up, and it deletes it through the console at the end.

import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { cpSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { countNetworkChanges, ensureChromium, visit } from '../src/browser.ts'
import { frameOf, noSidewaysScroll, tableEntry, waitForText } from '../src/frames.ts'
import { cli, privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { consoleCredentials } from '../src/console.ts'
import { e2eRoot, repoRoot, suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

declare const document: any
declare const window: any

type Element = any

const platform = target()
// The origin a browser sees, which on a server is the one with no port.
const consoleOrigin = new URL(platform.consolePublicUrl).origin
// A Studio host, with whatever follows it: a port on the local environment, the
// path alone on a server, whose printed addresses carry no port.
const studioHost = new RegExp(`^https://[a-z0-9]{20}\\.studio\\.${platform.domain.replaceAll('.', '\\.')}($|[:/])`)
const credentials = consoleCredentials()
const shots = join(repoRoot, '.cache', 'console-exit')

// The project this file makes and deletes, and what it puts on it.
const projectName = `exit-${Date.now()}`
const table = 'notes'
const bucket = 'notes-files'
const row = `a row of the exit ${Date.now()}`
const theSecret = `EXIT_SECRET_${Date.now()}`

let browser: Browser
let context: BrowserContext
let page: Page
let networkChanges: () => number
let projectRef = ''
let deleted = false
const requests: string[] = []
const errors: string[] = []
const notices: string[] = []
// pagesSeen is every page of the console this walk opened, so the run can prove
// it left none of them broken and reached the ones the milestone asks for.
const pagesSeen = new Set<string>()
// frameErrors are what Studio says about itself in the frames, kept apart.
const frameErrors: string[] = []

// sectionPage says whether a page of the console holds a Studio frame.
function sectionPage(url: string): boolean {
	return /\/projects\/[a-z0-9]{20}\/(database|authentication|storage|functions|realtime)(\/|$)/.test(new URL(url).pathname)
}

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
			url.startsWith(new URL(platform.sitePublicOrigin(projectRef === '' ? 'aaaaaaaaaaaaaaaaaaaa' : projectRef)).origin) ||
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
		const text = `${page.url()} ${message.text()} (${where})`
		if (message.text().startsWith('Failed to load resource:')) {
			notices.push(text)
			return
		}
		// Studio is a stock application in a frame and what it logs about itself is
		// not the console's. A message with no script behind it on a page that
		// holds a frame is the frame's too: the console's own name their script.
		if (studioHost.test(where) || (where === '' && sectionPage(page.url()))) frameErrors.push(text)
		else errors.push(text)
	})
	page.on('pageerror', (error) => {
		// A cross-origin frame's error arrives with no stack: one that names the
		// console's own scripts is the console's.
		const text = `${String(error)} ${error.stack ?? ''}`
		if (text.includes(`${consoleOrigin}/assets/`) || !sectionPage(page.url())) errors.push(`${page.url()} ${text}`)
		else frameErrors.push(`${page.url()} ${text}`)
	})
})

after(async () => {
	await browser?.close()
	if (projectRef !== '' && !deleted) {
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

// newProject makes a project on the projects page and answers its ref, on its overview.
async function newProject(name: string): Promise<string> {
	await page.click('button:has-text("New project")')
	await page.fill('dialog[open] #project-name', name)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForURL(/\/projects\/[a-z0-9]{20}$/, { timeout: 60_000 })
	await page.waitForSelector(`h1:has-text("${name}")`, { timeout: 60_000 })
	return new URL(page.url()).pathname.split('/').at(-1) ?? ''
}

async function navigations(): Promise<number> {
	return await page.evaluate(() => window.performance.getEntriesByType('navigation').length)
}

// whileItComesUp watches the new project's pages while its backend comes up: they
// poll, the backend entries of the menu turn into links, and the Database page
// waits and then frames Studio by itself.
async function whileItComesUp(): Promise<void> {
	assert.equal(await page.title(), `${projectName} · Sibilla`, 'the overview has no title of its own')
	await page.waitForSelector('.status:has-text("coming up")', { timeout: 60_000 })
	assert.equal(await page.locator('span.menu-entry:has-text("Database")').count(), 1, 'the menu is not disabled while the project comes up')
	const loaded = await navigations()

	// The Database page, through the router: while the project is not healthy it
	// says so and has no frame.
	await page.evaluate((path: string) => {
		window.history.pushState(null, '', path)
		window.dispatchEvent(new window.PopStateEvent('popstate'))
	}, `/projects/${projectRef}/database`)
	await page.waitForSelector('.notice-info:has-text("healthy")', { timeout: 60_000 })
	assert.equal(await page.locator('iframe.studio-iframe').count(), 0, 'a frame was put over a project that is not healthy')
	assert.deepEqual(
		await page.$$eval('a.menu-entry', (all: Element[]) => all.map((each) => each.textContent?.trim())),
		['Overview', 'Site', 'Mail', 'Functions', 'Settings'],
		'the menu of a project that is coming up does not open the console’s own pages, and those alone',
	)
	assert.match((await page.textContent('.notice-info')) ?? '', /coming up|healthy/, 'the notice does not say why')
	// The console's own pages of the backend open, and say what they wait for.
	for (const entry of ['Mail', 'Functions']) {
		await page.click(`a.menu-entry:has-text("${entry}")`)
		await page.waitForSelector(`.project-header-page:text-is("${entry}")`, { timeout: 30_000 })
		await page.waitForSelector('.project-body :text("once the project is healthy")', { timeout: 30_000 })
		assert.equal(await page.locator('.project-body .notice-danger').count(), 0, `the ${entry} page of a project that comes up is an error`)
	}
	await page.evaluate(() => window.history.go(-2))
	await page.waitForURL(new RegExp(`/projects/${projectRef}/database$`), { timeout: 30_000 })
	await page.waitForSelector('.project-header-page:text-is("Database")', { timeout: 30_000 })

	// The page polls on its own: the notice goes and the frame arrives, with no reload.
	await page.waitForSelector('.notice-info:has-text("healthy")', { state: 'detached', timeout: 20 * 60 * 1000 })
	await frameOf(page, '/project/default/editor', 'Table Editor', networkChanges)
	assert.equal(await navigations(), loaded, 'the page reloaded instead of polling')

	// The overview, healthy: the backend entries are links, and the key copies.
	await page.click('a.menu-entry:has-text("Overview")')
	await page.waitForSelector('.status:has-text("healthy")', { timeout: 60_000 })
	await page.waitForSelector('a.menu-entry:has-text("Database")', { timeout: 10_000 })
	assert.equal(await page.locator('span.menu-entry:has-text("Database")').count(), 0, 'the menu is still disabled after the project became healthy')
	await page.waitForSelector('#publishable-key[value^="sb_publishable_"]')
	await page.locator('.connect-field:has(#publishable-key) button:has-text("Copy")').click()
	await page.waitForSelector('.connect-field:has(#publishable-key) button:has-text("Copied")')
	const copied = String(await page.evaluate(() => window.navigator.clipboard.readText()))
	assert.match(copied, /^sb_publishable_/, `the copied value is ${copied}`)
	assert.ok(!copied.includes('sb_secret_'), 'a secret key reached the browser')
	// The commands name the real ref, and the push names its remote.
	const text = (await page.textContent('body')) ?? ''
	assert.match(text, new RegExp(`sibilla link ${projectRef}`), 'the commands do not name the project')
	assert.match(text, /sibilla db push --remote/, 'the push does not name its remote')
	assert.match(text, /sibilla deploy \.\/dist/, 'the commands do not show the deploy')
	// The login is on the project list, where a machine is signed in once.
	assert.ok(!text.includes('sibilla login'), 'the overview repeats the login command')
	assert.equal(await navigations(), loaded, 'the page reloaded to see the project become healthy')
}

// newProjectDeletedWhileItComesUp makes a second project and takes it away on
// its settings page, which has General, the backups, the backend and the delete only until it is healthy.
async function newProjectDeletedWhileItComesUp(): Promise<void> {
	const name = `exit-gone-${Date.now()}`
	const ref = await newProject(name)
	try {
		await theMenuOpens(390)
		await page.click('a.menu-entry:has-text("Settings")')
		await page.waitForSelector(`h1:has-text("${name} settings")`, { timeout: 60_000 })
		assert.deepEqual(
			await page.$$eval('section.card h2', (all: Element[]) => all.map((each) => each.textContent)),
			['General', 'Backups', 'Backend', `Delete ${name}`],
			'the settings of a project that comes up are not General, the backups, the backend and the delete',
		)
		assert.match((await page.textContent('.project-body')) ?? '', /once the project is healthy: it is\s*coming up/, 'the page does not say why the rest is not there')
		await page.click(`button:has-text("Delete ${name}")`)
		await page.fill('dialog[open] #confirm-name', name)
		await page.click('dialog[open] button[type="submit"]')
		await page.waitForURL(/\/projects$/, { timeout: 60_000 })
		await page.waitForFunction((gone: string) => !(document.body?.innerText ?? '').includes(gone), name, { timeout: 5 * 60_000 })
	} catch (error) {
		await deleteProject(ref).catch(() => undefined)
		throw error
	}
}

// theWalk is the milestone's exit, once: every page of it, in the order a person
// would open them.
async function theWalk(width: number): Promise<void> {
	await page.setViewportSize({ width, height: 900 })
	await signIn()

	// The project, in the list, under its own name.
	await page.waitForSelector(`a:has-text("${projectName}")`, { timeout: 60_000 })
	await noSidewaysScroll(page, 'the project list')

	// The project's own page, from the list.
	await page.click(`a:has-text("${projectName}")`)
	await page.waitForURL(new RegExp(`/projects/${projectRef}$`), { timeout: 60_000 })
	await page.waitForSelector(`h1:has-text("${projectName}")`, { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}`)
	await noSidewaysScroll(page, 'the overview')

	// A table, through the frame of the Database section.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Database")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/database$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/database`)
	const editor = await frameOf(page, '/project/default/editor', 'Table Editor', networkChanges)
	const entry = tableEntry(editor, table)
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
	await waitForText(page, editor, row, 'the table')
	assert.match(editor.url(), /\/project\/default\/editor\/\d+/, `the table was not opened: ${editor.url()}`)
	await noSidewaysScroll(page, 'the Database page')

	// The users.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Authentication")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/authentication$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/authentication`)
	const users = await frameOf(page, '/project/default/auth/users', 'Users', networkChanges)
	await waitForText(page, users, 'Users', 'the users')
	await noSidewaysScroll(page, 'the Authentication page')

	// A bucket.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Storage")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/storage$`), { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/storage`)
	const storage = await frameOf(page, '/project/default/storage/files', 'Files', networkChanges)
	const bucketEntry = storage.getByText(bucket, { exact: true }).first()
	await bucketEntry.waitFor({ timeout: 90_000 })
	await bucketEntry.click()
	const opened = Date.now() + 90_000
	while (Date.now() < opened) {
		if ((await storage.evaluate(() => document.body?.innerText ?? '')).includes('Edit bucket')) break
		await page.waitForTimeout(500)
	}
	assert.match(storage.url(), /\/storage\/files\/buckets\//, `the bucket was not opened: ${storage.url()}`)
	await noSidewaysScroll(page, 'the Storage page')

	// The site, with its deploys, and the earlier one brought back.
	await theMenuOpens(width)
	await page.click('a.menu-entry:has-text("Site")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}/site$`), { timeout: 60_000 })
	await page.waitForSelector('h2:has-text("Deploys")', { timeout: 60_000 })
	pagesSeen.add(`/projects/${projectRef}/site`)
	await noSidewaysScroll(page, 'the Site page')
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
	await noSidewaysScroll(page, 'the settings page')
	const secretValue = `a value written at ${width} px`
	await page.click('button:has-text("Add secret")')
	await page.waitForSelector('dialog[open]:has-text("Add a secret")', { timeout: 30_000 })
	await page.fill('dialog[open] #secret-name', theSecret)
	await page.fill('dialog[open] #secret-value', secretValue)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('.notice-success:has-text("A function picks it up within seconds")', { timeout: 60_000 })
	await page.waitForSelector(`.secret-list .secret-name:has-text("${theSecret}")`, { timeout: 30_000 })
	const secrets = await apiRequest(`/v1/projects/${projectRef}/secrets`)
	assert.equal(secrets.status, 200, `GET secrets answered ${secrets.status}`)
	const written = ((await secrets.json()) as { name: string; value: string }[]).find((secret) => secret.name === theSecret)
	assert.equal(written?.value, `sha256:${createHash('sha256').update(secretValue).digest('hex')}`, `${theSecret} is not the value written at ${width} px`)
	// The value is nowhere on the page.
	assert.equal((await page.textContent('body'))?.includes(secretValue), false, 'the secret’s value is on the page')
}

test('the milestone’s exit at 1440 px: sign in, a project, a table, the users, a bucket, the site, a secret, a rollback', async () => {
	await page.setViewportSize({ width: 1440, height: 900 })
	await signIn()
	projectRef = await newProject(projectName)
	await whileItComesUp()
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
	await page.setViewportSize({ width: 390, height: 900 })
	try {
		await signIn()
		await newProjectDeletedWhileItComesUp()
		await theWalk(390)
		await page.screenshot({ path: join(shots, 'settings-390.png'), fullPage: true })
	} finally {
		// The tests after this one open the switcher, which the folded menu hides.
		await page.setViewportSize({ width: 1440, height: 900 })
	}
})

test('a secret key revealed and an address typed for one project are not on the page of another', async () => {
	const other = suiteContext()
	const settingsOf = (ref: string): string => `/projects/${ref}/settings`
	const ownKey = '.key-row:has(h3:text-is("Secret")) p.mono'

	// Both pages are opened through the router, so going back a page keeps the
	// same document and finds the other project in the cache.
	await visit(page, `${platform.consolePublicUrl}${settingsOf(other.projectRef)}`)
	await page.waitForSelector('#site-url', { timeout: 60_000 })
	const otherSite = await page.inputValue('#site-url')
	// The switcher keeps the page: the settings of one project lead to the settings of the other.
	await page.click('.switcher-face')
	await page.click(`[role="menuitemradio"]:has-text("${projectName}")`)
	await page.waitForURL(new RegExp(`${settingsOf(projectRef)}$`), { timeout: 60_000 })
	await page.waitForSelector('#site-url', { timeout: 60_000 })

	await page.click('button:has-text("Reveal")')
	await page.waitForSelector(`${ownKey}:has-text("sb_secret_")`, { timeout: 60_000 })
	const revealed = (await page.textContent(ownKey)) ?? ''
	await page.fill('#site-url', 'https://typed-for-the-first.example.test')

	await page.evaluate(() => window.history.go(-1))
	await page.waitForSelector('dialog[open]:has-text("Leave without saving?")', { timeout: 30_000 })
	await page.click('dialog[open] button:has-text("Leave")')
	await page.waitForURL(new RegExp(`${settingsOf(other.projectRef)}$`), { timeout: 60_000 })
	await page.waitForSelector(`h1:has-text("${other.projectName} settings")`, { timeout: 60_000 })
	await page.waitForSelector('#site-url', { timeout: 60_000 })
	assert.equal((await page.textContent('body'))?.includes(revealed), false, 'the secret key of the first project is on the page of the second')
	assert.equal(await page.inputValue('#site-url'), otherSite, 'the address typed for the first project is on the page of the second')
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), true, 'the save would write to the second project')
})

test('deleting asks for the name, a wrong one does nothing, and the project is gone from every page at once', async () => {
	const other = suiteContext()
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/settings`)
	await page.waitForSelector(`h1:has-text("${projectName} settings")`, { timeout: 60_000 })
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
	deleted = true
	// The API still answers the project while its stack goes, and the console
	// shows it nowhere: not in the list, not in the switcher, not on its pages.
	const answered = await apiRequest(`/v1/projects/${projectRef}`)
	const going = answered.status === 200 ? ((await answered.json()) as { status: string }).status : `${answered.status}`
	assert.equal((await page.textContent('body'))?.includes(projectName), false, `the list shows the deleted project, which the API answers ${going}`)
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}`)
	await page.waitForSelector('h1:has-text("No such project")', { timeout: 30_000 })
	await visit(page, `${platform.consolePublicUrl}/projects/${other.projectRef}`)
	await page.click('.switcher-face', { timeout: 30_000 })
	await page.waitForSelector('[role="menu"][aria-label="Projects"]')
	const offered = await page.$$eval('[role="menuitemradio"]', (all: Element[]) => all.map((each) => each.textContent ?? ''))
	assert.equal(offered.some((text: string) => text.includes(projectName)), false, `the switcher offers the deleted project, which the API answers ${going}`)
	await page.keyboard.press('Escape')
	if (going !== 'GOING_DOWN') console.log(`# the API answered the deleted project ${going}, not GOING_DOWN: the check ran after it was gone`)
})

test('the walk left no page of the console broken, and reached no host but the console’s and the project’s', async () => {
	// Every page the milestone names was opened.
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
	if (frameErrors.length > 0) console.log(`   > ${frameErrors.length} error(s) of Studio itself, in the frames:\n${frameErrors.join('\n')}`)
	assert.deepEqual(errors, [], `the console's pages logged errors:\n${errors.join('\n')}`)
	const unexpected = notices.filter((notice) => !/status of (400|401|404)/.test(notice))
	assert.deepEqual(unexpected, [], `the browser complained about something else:\n${unexpected.join('\n')}`)
	for (const url of requests) {
		const allowed =
			url.startsWith(consoleOrigin) ||
			studioHost.test(url) ||
			url.startsWith(new URL(platform.sitePublicOrigin(projectRef)).origin) ||
			url.startsWith('data:') ||
			url.startsWith('blob:')
		assert.ok(allowed, `the walk reached ${url}`)
	}
})
