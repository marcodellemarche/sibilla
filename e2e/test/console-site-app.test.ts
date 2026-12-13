// The Site page of an app in a real browser, on a project with no backend that
// the file makes and deletes: deploys, variables, credentials, logs, a retry.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { join } from 'node:path'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type Page } from 'playwright'
import { ensureChromium } from '../src/browser.ts'
import { consoleCredentials } from '../src/console.ts'
import { e2eRoot, repoRoot } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

declare const document: any

type Deploy = { number: number; kind: string; digest: string | null; state: string; reason: string; live: boolean }
type Site = { live: number | null; pending: number | null; deploys: Deploy[] }

const platform = target()
const registry = platform.imageRegistry
const credentials = consoleCredentials()
const consoleOrigin = new URL(platform.consolePublicUrl).origin
const run = randomBytes(4).toString('hex')
const shots = join(repoRoot, '.cache', 'console-app')
let ref = ''
let browser: Browser
let page: Page
const errors: string[] = []

function docker(args: string[]): string {
	const result = spawnSync('docker', args, { encoding: 'utf8', cwd: repoRoot })
	if (result.status !== 0) throw new Error(`docker ${args.join(' ')} exited ${result.status}:\n${result.stdout}${result.stderr}`)
	return result.stdout.trim()
}

// buildImage builds the apps test's app, pushes it and answers the reference by
// digest the cluster pulls.
function buildImage(mode: string): string {
	const versions = spawnSync('bash', ['-c', 'source deploy/versions.env && printf %s "$SIBILLA_API_BUILD_IMAGE"'], { cwd: repoRoot, encoding: 'utf8' })
	assert.equal(versions.status, 0, versions.stderr)
	assert.ok(registry !== null)
	const tag = `${registry.push}/sibilla-e2e-app:console-${mode}-${run}`
	docker(['build', '-q', '--build-arg', `BUILD_IMAGE=${versions.stdout}`, '--build-arg', `MODE=${mode}`, '-t', tag, join(e2eRoot, 'app-image')])
	docker(['push', '-q', tag])
	const pushed = docker(['inspect', '-f', '{{range .RepoDigests}}{{println .}}{{end}}', tag])
		.split('\n')
		.find((line) => line.startsWith(`${registry.push}/sibilla-e2e-app@`))
	assert.ok(pushed !== undefined, `no digest for ${tag}`)
	return pushed.replace(registry.push, registry.cluster)
}

async function api(path: string, init: RequestInit = {}): Promise<{ status: number; body: unknown; text: string }> {
	const response = await apiRequest(`/platform/projects/${ref}${path}`, platform.platformToken(), init)
	const text = await response.text()
	let body: unknown = null
	try {
		body = JSON.parse(text)
	} catch {
		body = null
	}
	return { status: response.status, body, text }
}

const json = (method: string, body: unknown): RequestInit => ({
	method,
	headers: { 'Content-Type': 'application/json' },
	body: JSON.stringify(body),
})

async function site(): Promise<Site> {
	const answer = await api('/site')
	assert.equal(answer.status, 200, answer.text)
	return answer.body as Site
}

async function settled(number: number, state: 'ready' | 'failed'): Promise<Deploy> {
	const deadline = Date.now() + 300_000
	while (Date.now() < deadline) {
		const deploy = (await site()).deploys.find((one) => one.number === number)
		if (deploy !== undefined && deploy.state === state) return deploy
		if (deploy !== undefined && deploy.state !== 'pending') assert.fail(`deploy ${number} is ${deploy.state}: ${deploy.reason}`)
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	throw new Error(`deploy ${number} is not ${state} after 300 s`)
}

async function deployImage(image: string): Promise<number> {
	const answer = await api('/site/deploys', json('POST', { image, port: 3000, memory_mib: 128 }))
	assert.equal(answer.status, 202, answer.text)
	return (answer.body as Deploy).number
}

function card(name: string) {
	return page.locator('section', { has: page.getByRole('heading', { name, level: 2 }) })
}

if (registry === null) {
	test('the Site page of an app needs a registry the suite can push to, which this target has not', { skip: true }, () => {})
} else {
	let crashed = 0
	let serving = 0
	let digest = ''

	before(async () => {
		const crashImage = buildImage('crash')
		const appImage = buildImage('serve')
		const orgs = await apiRequest('/v1/organizations')
		const org = ((await orgs.json()) as { id: string }[])[0]?.id
		assert.ok(org !== undefined, 'the token has no organization')
		const created = await apiRequest('/v1/projects', platform.platformToken(), json('POST', { name: `console app ${run}`, organization_slug: org, backend: false }))
		const body = (await created.json()) as { ref: string }
		assert.equal(created.status, 201, JSON.stringify(body))
		ref = body.ref

		crashed = await deployImage(crashImage)
		await settled(crashed, 'failed')
		serving = await deployImage(appImage)
		digest = (await settled(serving, 'ready')).digest ?? ''

		ensureChromium()
		browser = await chromium.launch({ args: platform.browserArgs })
		const context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 } })
		page = await context.newPage()
		// The run before a restart that never happened is a 404 the page shows, and
		// the session route answers 401 to the sign-in page before anyone signed in.
		page.on('console', (message) => {
			if (message.type() !== 'error') return
			if (message.text().startsWith('Failed to load resource:') && /status of 404/.test(message.text())) return
			if (message.text().startsWith('Failed to load resource:') && /status of 401/.test(message.text()) && new URL(page.url()).pathname === '/sign-in') return
			errors.push(`${page.url()} ${message.text()}`)
		})
		page.on('pageerror', (error) => errors.push(`${page.url()} ${String(error)}`))
		await page.goto(`${platform.consolePublicUrl}/sign-in`)
		await page.fill('#email', credentials.email)
		await page.fill('#password', credentials.password)
		await page.click('button[type="submit"]')
		await page.waitForSelector('h1:has-text("Projects")')
	})

	after(async () => {
		await browser?.close()
		if (ref !== '') await deleteProject(ref).catch(() => undefined)
		assert.deepEqual(errors, [], `the page logged errors:\n${errors.join('\n')}`)
	})

	test('the page lists the image deploys with their states, and the failed one with its reason', async () => {
		await page.goto(`${consoleOrigin}/projects/${ref}/site`)
		await page.getByRole('heading', { name: 'Variables', level: 2 }).waitFor({ timeout: 60_000 })
		const facts = (await page.locator('.site-facts').textContent()) ?? ''
		assert.match(facts, new RegExp(`deploy ${serving}, deployed`))
		assert.ok(facts.includes(digest.slice(0, 'sha256:'.length + 12)), `the live line does not carry the short digest of ${digest}: ${facts}`)
		const failedRow = page.locator('tbody', { has: page.locator('td.mono', { hasText: new RegExp(`^${crashed}$`) }) })
		await failedRow.getByText('failed').waitFor()
		await failedRow.getByText('the app keeps crashing').waitFor()
		await failedRow.getByText('e2e app: crashing on purpose').waitFor()
		const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
		assert.ok(overflow <= 0, `the page scrolls sideways by ${overflow} px`)
		await page.screenshot({ path: join(shots, 'site-app-390.png'), fullPage: true })
	})

	test('a variable is written through the page and its value never comes back', async () => {
		const variables = card('Variables')
		await variables.getByRole('button', { name: 'Add variable' }).click()
		const dialog = page.getByRole('dialog')
		await dialog.getByLabel('Name').fill('GREETING')
		await dialog.getByLabel('Value').fill(`hello-${run}`)
		await dialog.getByRole('button', { name: 'Add variable' }).click()
		await dialog.waitFor({ state: 'detached' })
		await variables.getByText('GREETING is set').waitFor()
		const listed = await api('/app/env')
		assert.match(listed.text, /"GREETING"/)
		assert.ok(!(await page.content()).includes(`hello-${run}`), 'the value is on the page')

		await variables.getByRole('button', { name: 'Remove GREETING' }).click()
		await page.getByRole('dialog').getByRole('button', { name: 'Remove GREETING' }).click()
		await variables.getByText('GREETING is removed').waitFor()
		assert.doesNotMatch((await api('/app/env')).text, /"GREETING"/)
	})

	test('the registry credentials are set and removed through the page', async () => {
		const credentialsCard = card('Registry')
		await credentialsCard.getByRole('button', { name: 'Set credentials' }).click()
		const dialog = page.getByRole('dialog')
		await dialog.getByLabel('Registry').fill('registry.example.com')
		await dialog.getByLabel('User').fill('ci')
		await dialog.getByLabel('Token').fill(`token-${run}`)
		await dialog.getByRole('button', { name: 'Save credentials' }).click()
		await dialog.waitFor({ state: 'detached' })
		await credentialsCard.getByText('registry.example.com').first().waitFor()
		const read = await api('/app/registry')
		assert.equal(read.status, 200, read.text)
		assert.ok(!read.text.includes(`token-${run}`), 'the API answered the token')

		await credentialsCard.getByRole('button', { name: 'Remove credentials' }).click()
		await page.getByRole('dialog').getByRole('button', { name: 'Remove credentials for registry.example.com' }).click()
		await credentialsCard.getByText('No credentials.').waitFor()
		assert.equal((await api('/app/registry')).status, 404)
	})

	test('the logs show the current run, and say when there is no previous one', async () => {
		const logs = card('Logs')
		await logs.locator('pre.app-logs', { hasText: 'e2e app: listening on 0.0.0.0:3000' }).waitFor()
		await logs.getByRole('button', { name: 'Previous' }).click()
		await logs.getByText('the app has not restarted').waitFor()
		await logs.getByRole('button', { name: 'Current' }).click()
		await logs.getByRole('button', { name: 'Refresh' }).click()
		await logs.locator('pre.app-logs', { hasText: 'listening' }).waitFor()
	})

	test('a failed image tried again is pending, fails again, and the live one keeps serving', async () => {
		await page.getByRole('button', { name: `Roll back to deploy ${crashed}` }).click()
		await page.locator('.notice', { hasText: `deploy ${crashed} is pending` }).waitFor()
		await page.locator('.site-facts', { hasText: 'pending' }).waitFor()
		await settled(crashed, 'failed')
		const now = await site()
		assert.equal(now.live, serving)
		assert.equal(now.pending, null)
		await page.locator('.site-facts', { hasText: 'pending' }).waitFor({ state: 'detached', timeout: 30_000 })
	})
}
