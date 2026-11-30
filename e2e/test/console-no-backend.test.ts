// The project without a backend that no-backend.test.ts leaves, in the console
// at 390 px: a third backend added and removed with the site serving, then the delete.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { consoleCredentials } from '../src/console.ts'
import { repoRoot, siteOnlyProjectName } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

// The few globals the callbacks a page evaluates touch. The suite compiles
// without the DOM library, and adding it would change every other file's fetch.
declare const document: any
declare const window: any

const platform = target()
const credentials = consoleCredentials()
const consoleOrigin = new URL(platform.consolePublicUrl).origin
const shots = join(repoRoot, '.cache', 'console-app')
const name = siteOnlyProjectName()
// What the site serves when this file starts, which it must keep serving.
let marker = ''

let browser: Browser
let context: BrowserContext
let page: Page
let ref = ''
let deleted = false
const errors: string[] = []

before(async () => {
	ensureChromium()
	browser = await chromium.launch({ args: platform.browserArgs })
	context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 } })
	await context.route('**/*', (route) => {
		const url = route.request().url()
		if (url.startsWith(consoleOrigin) || url.startsWith('data:')) {
			void route.continue()
			return
		}
		void route.abort()
	})
	page = await context.newPage()
	page.on('console', (message) => {
		if (message.type() !== 'error') return
		// The session route's 401 to a page nobody signed in to is expected.
		if (message.text().startsWith('Failed to load resource:') && /status of 401/.test(message.text())) return
		errors.push(`${page.url()} ${message.text()}`)
	})
	page.on('pageerror', (error) => errors.push(`${page.url()} ${String(error)}`))
	mkdirSync(shots, { recursive: true })
})

after(async () => {
	await browser?.close()
	if (ref !== '' && !deleted) await deleteProject(ref).catch(() => undefined)
})

async function signIn(): Promise<void> {
	await page.goto(`${platform.consolePublicUrl}/sign-in`)
	const form = page.locator('#email')
	const projects = page.locator('h1:has-text("Projects")')
	await form.or(projects).first().waitFor()
	if (await projects.isVisible()) return
	await page.fill('#email', credentials.email)
	await page.fill('#password', credentials.password)
	await page.click('button[type="submit"]')
	await projects.waitFor()
}

async function noSidewaysScroll(where: string): Promise<void> {
	const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	assert.ok(overflow <= 0, `${where} scrolls sideways by ${overflow} px`)
}

// headerStatus is the status word beside the project's name.
async function headerStatus(): Promise<string> {
	return ((await page.locator('.project-header .status').textContent()) ?? '').trim()
}

async function untilStatus(word: string, minutes: number): Promise<void> {
	await page.waitForFunction(
		(wanted: string) => (document.querySelector('.project-header .status')?.textContent ?? '').trim() === wanted,
		word,
		{ timeout: minutes * 60_000, polling: 1000 },
	)
}

async function menuGroups(): Promise<string[]> {
	return await page.$$eval('.menu-group > p', (all: any[]) => all.map((each) => each.textContent))
}

// servedMarker is what the site serves at /, which is the deploy that is live.
async function servedMarker(): Promise<string> {
	const answer = await fetch(`${platform.siteOrigin(ref)}/`, { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	const match = /<h1>([^<]*)<\/h1>/.exec(await answer.text())
	return match?.[1] ?? `nothing (${answer.status})`
}

async function shoot(what: string): Promise<void> {
	for (const scheme of ['dark', 'light'] as const) {
		await page.emulateMedia({ colorScheme: scheme })
		await page.screenshot({ path: join(shots, `site-only-${what}-390-${scheme}.png`), fullPage: true })
	}
	await page.emulateMedia({ colorScheme: 'dark' })
}

test('the project without a backend has App and Project in its menu, its deploy on the overview, and a settings page of its own', async () => {
	const listed = await apiRequest('/v1/projects')
	const found = ((await listed.json()) as { name: string; ref: string; status: string }[]).find((one) => one.name === name)
	assert.ok(found !== undefined, `there is no project ${name}: no-backend.test.ts makes it`)
	assert.equal(found.status, 'INACTIVE', `${name} is ${found.status}, not a project without a backend`)
	ref = found.ref
	marker = await servedMarker()
	assert.doesNotMatch(marker, /^nothing/, 'the site serves no deploy')

	await signIn()
	await page.goto(`${platform.consolePublicUrl}/projects/${ref}`)
	await untilStatus('site only', 1)
	assert.deepEqual(await menuGroups(), ['App', 'Project'])
	assert.equal(await page.locator('text=Connect your app').count(), 0, 'a project with no backend says how to connect to one')
	await page.locator('button:has-text("Add backend")').waitFor()
	await page.locator('a:has-text("Visit site")').waitFor({ timeout: 60_000 })
	await noSidewaysScroll('the overview of a site only project')
	await shoot('overview')

	await page.click('button.menu-toggle')
	await page.click('a.menu-entry:has-text("Settings")')
	await page.waitForSelector('h1:has-text("Settings")')
	assert.deepEqual(
		await page.$$eval('section.card h2', (all: any[]) => all.map((each) => each.textContent)),
		['General', 'Backend', `Delete ${name}`],
	)
	assert.match((await page.locator('section.card-danger').textContent()) ?? '', /the site and its domains go with it/i)
	await noSidewaysScroll('the settings of a site only project')
	await shoot('settings')
})

test('Add backend brings it up like a new project, and the site keeps serving', async () => {
	await page.click('button:has-text("Add backend")')
	await page.waitForSelector('dialog[open]:has-text("Add a backend")')
	await noSidewaysScroll('the add dialog')
	await page.click('dialog[open] button:has-text("Add backend")')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })
	assert.equal(await headerStatus(), 'coming up')
	await untilStatus('healthy', 20)
	assert.deepEqual(await menuGroups(), ['App', 'Backend', 'Project'])
	assert.equal(await servedMarker(), marker, 'the site changed with the backend')
	await page.locator('h2:has-text("API keys")').waitFor({ timeout: 60_000 })
})

test('Remove backend asks for the name, says where the copy goes, and leaves the site', async () => {
	await page.click('button:has-text("Remove backend")')
	const dialog = page.locator('dialog[open]')
	await dialog.locator('text=Final copy').waitFor()
	await page.waitForFunction(() => !document.querySelector('dialog[open] .skeleton'), undefined, { timeout: 30_000 })
	const submit = dialog.locator('button[type="submit"]')
	assert.equal((await submit.textContent())?.trim(), `Remove the backend of ${name}`)
	await page.fill('dialog[open] #confirm-backend-name', 'not the name')
	assert.equal(await submit.isDisabled(), true, 'the removal is enabled with another name')
	await page.fill('dialog[open] #confirm-backend-name', name)
	// Without backups the dialog says the data is lost, and wants the choice made.
	if ((await dialog.locator('#without-copy').count()) > 0) {
		assert.match((await dialog.textContent()) ?? '', /the data is lost/)
		assert.equal(await submit.isDisabled(), true, 'the removal without a copy needs the explicit choice')
		await page.check('dialog[open] #without-copy')
	} else {
		assert.match((await dialog.textContent()) ?? '', /the backup bucket/)
	}
	await noSidewaysScroll('the remove dialog')
	await shoot('remove')
	await submit.click()
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })
	assert.equal(await headerStatus(), 'removing backend')
	assert.equal(await servedMarker(), marker, 'the site stopped while the backend goes')
	await untilStatus('site only', 20)
	assert.deepEqual(await menuGroups(), ['App', 'Project'])
	assert.equal(await servedMarker(), marker, 'the site changed with the removal')
	await page.locator('button:has-text("Add backend")').waitFor()
})

function kubectl(args: string[]): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, { encoding: 'utf8', env: { ...process.env, KUBECONFIG: platform.kubeconfigPath() } })
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

test('the delete removes the project, its site, its Ingress and its domains', async () => {
	const listed = await apiRequest(`/platform/projects/${ref}/site/domains`)
	assert.equal(listed.status, 200, `GET domains answered ${listed.status}`)
	const hosts = ((await listed.json()) as { domains: { host: string }[] }).domains.map((domain) => domain.host)
	await deleteProject(ref)
	deleted = true
	const gone = await fetch(`${platform.siteOrigin(ref)}/`, { signal: AbortSignal.timeout(15000) }).catch(() => null)
	assert.ok(gone === null || gone.status === 404, `the site answered ${gone?.status} after the delete`)
	if (platform.name === 'local') {
		const deadline = Date.now() + 60_000
		while (kubectl(['get', 'ingress', '-n', 'sibilla-system', `sibilla-site-${ref}`]).status === 0) {
			assert.ok(Date.now() < deadline, 'the site Ingress is still there after 60 s')
			await new Promise((resolve) => setTimeout(resolve, 2000))
		}
		const domains = kubectl(['get', 'ingress', '-n', 'sibilla-system', '-l', 'sibilla.dev/custom-domain=true', '-o', 'jsonpath={.items[*].spec.rules[0].host}'])
		for (const host of hosts) assert.ok(!domains.output.includes(host), `the Ingress of ${host} is still there: ${domains.output}`)
	}
})

test('nothing logged an error', () => {
	assert.deepEqual(errors, [])
})
