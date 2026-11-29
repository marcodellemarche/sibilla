// The settings and mail pages in a real browser: the addresses saved and
// refused, the mail saved and previewed, the secret key revealed and hidden, a
// function secret written, replaced and removed, and the delete.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { createHash } from 'node:crypto'
import { join } from 'node:path'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import { countNetworkChanges, ensureChromium, visit } from '../src/browser.ts'
import { apiRequest } from '../src/keys.ts'
import { consoleCredentials } from '../src/console.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

// The few globals the callbacks a page evaluates touch. The suite compiles
// without the DOM library, and adding it would change every other file's fetch.
declare const document: any
declare const window: any
declare const localStorage: any
declare const sessionStorage: any
declare const getComputedStyle: any

type Element = any

const platform = target()
// The origin a browser sees, which on a server is the one with no port.
const consoleOrigin = new URL(platform.consolePublicUrl).origin
const { projectRef, projectName, publishableKey } = suiteContext()
const projectBrowserOrigin = new URL(platform.projectPublicUrl(projectRef)).origin
const credentials = consoleCredentials()
const settingsPath = `/projects/${projectRef}/settings`
const shots = join(repoRoot, '.cache', 'console-settings')

// theSecret is the secret this file writes, and the value its function reads
// back. It is unique per run, so a value an earlier run left cannot pass.
const theSecret = `CONSOLE_SECRET_${Date.now()}`
const firstValue = 'the first value the page wrote'
const secondValue = 'the second value the page wrote'

// aFunction is a function of the project this file deploys, which answers the
// secret's value: the only way to see that a secret really reached the runtime.
const aFunction = 'consolesecret'
const functionSource = `Deno.serve(() => new Response(Deno.env.get("${theSecret}") ?? "unset"))`

let browser: Browser
let context: BrowserContext
let page: Page
let networkChanges: () => number
const requests: string[] = []
// previewRefusals are the browser's own words for what the preview frame refused to do.
const previewRefusals: string[] = []
const errors: string[] = []
const notices: string[] = []
// bodies is every answer the console gave the browser, so the run can prove a
// secret key is in none of them but the one route that is asked for it.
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
		if (url.startsWith(consoleOrigin) || url.startsWith(projectBrowserOrigin) || url.startsWith('data:')) {
			void route.continue()
			return
		}
		void route.abort()
	})
	networkChanges = countNetworkChanges(context)
	context.on('response', (response) => {
		if (!response.url().startsWith(consoleOrigin) || response.url().includes('/assets/')) return
		void response
			.text()
			.then((body) => bodies.push(`${response.url()} ${body}`))
			.catch(() => undefined)
	})
	page = await context.newPage()
	page.on('console', (message) => {
		if (message.type() !== 'error') return
		if (message.text().startsWith('Failed to load resource:')) {
			notices.push(`${page.url()} ${message.text()}`)
			return
		}
		// The mail preview's frame refusing the image and the script of the
		// template the preview test writes: what that test asks for.
		if (/violates the following Content Security Policy directive: "img-src data:"|Blocked script execution in '[^']*\/_console\/mail-preview'/.test(message.text())) {
			previewRefusals.push(message.text())
			return
		}
		errors.push(`${page.url()} ${message.text()}`)
	})
	page.on('pageerror', (error) => errors.push(`${page.url()} ${String(error)}`))
})

let original: { site_url: string; uri_allow_list: string } | null = null

// The addresses go back to what they were, for a project kept for another run.
after(async () => {
	await browser?.close()
	if (original === null) return
	const restored = await apiRequest(`/v1/projects/${projectRef}/config/auth`, platform.platformToken(), {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(original),
	})
	assert.equal(restored.status, 200, `restoring the addresses answered ${restored.status}`)
})

// signIn signs the page in through the form and lands on the project list, or
// finds it already signed in.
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
}

// openSettings opens the settings page and waits for the project to be read.
async function openSettings(): Promise<void> {
	await visit(page, `${platform.consolePublicUrl}${settingsPath}`)
	await page.waitForSelector('h1:has-text("settings")', { timeout: 60_000 })
	await page.waitForFunction(() => document.querySelector('.skeleton') === null, undefined, { timeout: 60_000 })
}

// openMail opens the mail page on one mail and waits for the mail to be read.
async function openMail(kind = 'magic_link'): Promise<void> {
	await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/mail?mail=${kind}`)
	await page.waitForSelector(`section.mail-kind[data-kind="${kind}"]`, { timeout: 60_000 })
}

// readConfig is the API's own answer to the auth settings, read with the
// suite's token: what the page saved, seen without the page.
async function readConfig(): Promise<{ site_url: string; uri_allow_list: string }> {
	const answer = await apiRequest(`/v1/projects/${projectRef}/config/auth`)
	assert.equal(answer.status, 200, `GET config/auth answered ${answer.status}`)
	return (await answer.json()) as { site_url: string; uri_allow_list: string }
}

// readSecrets is the API's own list of the project's secrets, names and digests.
async function readSecrets(): Promise<{ name: string; value: string; updated_at?: string }[]> {
	const answer = await apiRequest(`/v1/projects/${projectRef}/secrets`)
	assert.equal(answer.status, 200, `GET secrets answered ${answer.status}`)
	return (await answer.json()) as { name: string; value: string; updated_at?: string }[]
}

// storageOf is everything the page has in browser storage, as one string.
async function storageOf(one: Page): Promise<string> {
	return await one.evaluate(() => {
		const all: Record<string, string> = {}
		for (const store of [localStorage, sessionStorage]) {
			for (let index = 0; index < store.length; index++) {
				const name = store.key(index)
				all[name] = store.getItem(name)
			}
		}
		return JSON.stringify(all)
	})
}

// untilTrue polls what a write takes to reach the runtime: the sync sidecar's
// poll, a download, a worker. Deploys settle well inside ten seconds.
async function untilTrue(what: () => Promise<void>, deadlineMs: number, message: string): Promise<void> {
	const deadline = Date.now() + deadlineMs
	for (;;) {
		try {
			await what()
			return
		} catch (error) {
			if (Date.now() > deadline) {
				throw new Error(`${message} within ${deadlineMs / 1000}s: ${error instanceof Error ? error.message : String(error)}`)
			}
		}
		await new Promise((resolve) => setTimeout(resolve, 1000))
	}
}

// invokeTheFunction calls the deployed function the way an app does, with the
// publishable key and nothing else.
async function invokeTheFunction(): Promise<string> {
	const answer = await fetch(`${platform.projectUrl(projectRef)}/functions/v1/${aFunction}`, {
		headers: { apikey: publishableKey },
		signal: AbortSignal.timeout(30000),
	})
	const body = await answer.text()
	if (!answer.ok) throw new Error(`the function answered ${answer.status}: ${body}`)
	return body
}

// deployTheFunction puts the function the secret is read from on the project,
// through the platform's own route: the page is what this file is about, and
// e2e/test/functions.test.ts is what proves the CLI's upload.
async function deployTheFunction(): Promise<void> {
	const boundary = `----sibilla${Date.now()}`
	const metadata = JSON.stringify({ name: aFunction, entrypoint_path: `index.ts`, verify_jwt: false })
	const body =
		`--${boundary}\r\nContent-Disposition: form-data; name="metadata"\r\nContent-Type: application/json\r\n\r\n${metadata}\r\n` +
		`--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="index.ts"\r\nContent-Type: application/typescript\r\n\r\n${functionSource}\r\n` +
		`--${boundary}--\r\n`
	const answer = await apiRequest(`/v1/projects/${projectRef}/functions/deploy?slug=${aFunction}`, platform.platformToken(), {
		method: 'POST',
		headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` },
		body,
	})
	assert.ok(answer.ok, `deploying ${aFunction} answered ${answer.status}: ${await answer.text()}`)
}

test('the page is the mockup’s, and the menu carries it under Project', async () => {
	await signIn()
	await openSettings()
	// The menu's own entry is marked current, and it is the one under Project.
	const current = await page.locator('.menu-entry[aria-current="page"]').textContent()
	assert.equal(current, 'Settings', `the current entry of the menu is ${current}`)
	const groups = await page.$$eval('.menu-group > p', (all) => all.map((each: Element) => each.textContent))
	assert.deepEqual(groups, ['App', 'Backend', 'Project'], `the menu groups are ${JSON.stringify(groups)}`)

	// The sections the mockup draws, in its order.
	const cards = await page.$$eval('section.card h2', (all) => all.map((each: Element) => each.textContent))
	assert.deepEqual(cards, [
		'General',
		'Sign-in addresses',
		'API keys',
		'Function secrets',
		'Backend',
		`Delete ${projectName}`,
	])

	// General is read-only: the name and the ref, and there is no way to rename.
	assert.equal(await page.inputValue('#project-name'), projectName)
	assert.equal(await page.getAttribute('#project-name', 'readonly'), '')
	assert.equal(await page.inputValue('#project-ref'), projectRef)
	assert.equal(await page.getAttribute('#project-ref', 'readonly'), '')
	assert.equal(await page.locator('section.card:has-text("General") button:has-text("Save")').count(), 0, 'General offers a save')

	// The publishable key is the project's, and it copies.
	assert.equal(await page.inputValue('#site-url').then((value) => value.length > 0), true, 'the site URL is empty')
	await page.locator('.key-row:has-text("Publishable") button:has-text("Copy")').click()
	await page.waitForSelector('.key-row:has-text("Publishable") button:has-text("Copied")')
	assert.equal(String(await page.evaluate(() => window.navigator.clipboard.readText())), publishableKey, 'the publishable key did not copy')

	// The ref copies too.
	await page.locator('.input-with-copy button:has-text("Copy")').click()
	await page.waitForSelector('.input-with-copy button:has-text("Copied")')
	assert.equal(String(await page.evaluate(() => window.navigator.clipboard.readText())), projectRef, 'the ref did not copy')
})

test('the addresses are the API’s, one per line, and a save is off until one changes', async () => {
	await openSettings()
	const config = await readConfig()
	assert.equal(await page.inputValue('#site-url'), config.site_url, 'the site URL is not what the API answers')
	assert.equal(
		await page.inputValue('#uri-allow-list'),
		config.uri_allow_list
			.split(',')
			.map((entry) => entry.trim())
			.filter((entry) => entry !== '')
			.join('\n'),
		'the allowed redirect addresses are not the API’s, one per line',
	)
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), true, 'the save is on with nothing changed')
	// Writing the same addresses differently is not a change.
	await page.fill('#site-url', ` ${config.site_url} `)
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), true, 'a space counts as a change')
	await page.fill('#site-url', config.site_url)
})

test('a changed address is saved, the API answers it, and only the field that changed is sent', async () => {
	await openSettings()
	const before = await readConfig()
	original = { site_url: before.site_url, uri_allow_list: before.uri_allow_list }
	const site = `https://console-e2e-${Date.now()}.example.test`

	// What the page sends is watched: a save of one field carries one field.
	const sent: string[] = []
	const watch = (route: any): void => {
		sent.push(route.request().postData() ?? '')
		void route.continue()
	}
	await context.route(`**/api/v1/projects/${projectRef}/config/auth`, watch)
	try {
		await page.fill('#site-url', site)
		await page.click('button:has-text("Save sign-in addresses")')
		await page.waitForSelector('.notice-success:has-text("about a minute")', { timeout: 60_000 })
	} finally {
		await context.unroute(`**/api/v1/projects/${projectRef}/config/auth`, watch)
	}

	assert.equal(sent.length, 1, `the page sent ${sent.length} writes: ${JSON.stringify(sent)}`)
	assert.deepEqual(JSON.parse(sent[0] ?? '{}'), { site_url: site }, `the save sent ${sent[0]}`)
	const after = await readConfig()
	assert.equal(after.site_url, site, `the API answers ${after.site_url}`)
	assert.equal(after.uri_allow_list, before.uri_allow_list, 'a save of the site URL changed the allow list')
	// The saved values are what the page shows, and the save is off again.
	assert.equal(await page.inputValue('#site-url'), site)
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), true, 'the save is still on after a save')

	// The list is saved the same way, and the API answers it as one string.
	const list = `${site}/**\nhttp://localhost:5173/**`
	await page.fill('#uri-allow-list', list)
	await page.click('button:has-text("Save sign-in addresses")')
	await page.waitForSelector('.notice-success:has-text("about a minute")', { timeout: 60_000 })
	const withList = await readConfig()
	assert.equal(withList.uri_allow_list, `${site}/**,http://localhost:5173/**`, `the API answers ${withList.uri_allow_list}`)
})

test('a refused address is the API’s message, and what was typed stays', async () => {
	await openSettings()
	const before = await readConfig()
	await page.fill('#site-url', 'not a URL')
	await page.click('button:has-text("Save sign-in addresses")')
	await page.waitForSelector('.notice-danger', { timeout: 60_000 })
	const message = (await page.textContent('.notice-danger')) ?? ''
	assert.match(message, /site_url must be an absolute http or https URL/, `the refusal is ${message}`)
	// The refusal is next to the form, which still holds what was typed.
	assert.equal(await page.inputValue('#site-url'), 'not a URL', 'the refusal lost what was typed')
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), false, 'the save is off after a refusal')
	assert.deepEqual(await readConfig(), before, 'a refused save changed the settings')

	// Back to what the API has, so the tests after this one start clean.
	await page.fill('#site-url', before.site_url)
	assert.equal(await page.isDisabled('button:has-text("Save sign-in addresses")'), true, 'the save is on with the API’s own value')
})

// The mail the console writes is cleared at the end, for a project kept for another run.
const mailCleared = {
	smtp_admin_email: '',
	smtp_sender_name: '',
	mailer_subjects_magic_link: '',
	mailer_templates_magic_link_content: '',
	mailer_subjects_recovery: '',
	mailer_templates_recovery_content: '',
}

async function readMail(): Promise<Record<string, unknown>> {
	const answer = await apiRequest(`/v1/projects/${projectRef}/config/auth`)
	assert.equal(answer.status, 200, `GET config/auth answered ${answer.status}`)
	return (await answer.json()) as Record<string, unknown>
}

after(async () => {
	const cleared = await apiRequest(`/v1/projects/${projectRef}/config/auth`, platform.platformToken(), {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(mailCleared),
	})
	assert.equal(cleared.status, 200, `clearing the mail answered ${cleared.status}`)
})

for (const width of [1440, 390]) {
	test(`the mail is saved, shown again and cleared at ${width} px`, async () => {
		await page.setViewportSize({ width, height: 900 })
		try {
			const kind = width === 1440 ? 'magic_link' : 'recovery'
			await openMail(kind)
			const sender = `console-${width}@example.test`
			const subject = `Console subject ${width} ${Date.now()}`
			const template = `<p><a href="{{ .ConfirmationURL }}">console ${width}</a></p>\n`
			assert.equal(await page.isDisabled('button:has-text("Save mail")'), true, 'the mail save is on with nothing changed')
			// One mail at a time: the page holds the fields of this one only.
			assert.equal(await page.locator('#mail-subject').count(), 1)
			assert.equal(await page.getAttribute('#mail-subject', 'name'), `mailer_subjects_${kind}`)

			await page.fill('#mail-sender-email', sender)
			await page.fill('#mail-sender-name', `Console ${width}`)
			await page.fill('#mail-subject', subject)
			// The template comes from a file, the way a person loads one from their repository.
			await page.setInputFiles('#mail-file', {
				name: `${kind}.html`,
				mimeType: 'text/html',
				buffer: Buffer.from(template),
			})
			assert.equal(await page.inputValue('#mail-template'), template, 'the file did not land in the template')
			const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
			assert.ok(overflow <= 0, `the page scrolls sideways by ${overflow} px with the mail filled in`)
			await page.click('button:has-text("Save mail")')
			await page.waitForSelector('.mail-form .notice-success', { timeout: 60_000 })

			const saved = await readMail()
			assert.equal(saved.smtp_admin_email, sender)
			assert.equal(saved[`mailer_subjects_${kind}`], subject)
			assert.equal(saved[`mailer_templates_${kind}_content`], template)

			// A page read again shows what the API has.
			await openMail(kind)
			assert.equal(await page.inputValue('#mail-sender-email'), sender)
			assert.equal(await page.inputValue('#mail-subject'), subject)
			assert.equal(await page.inputValue('#mail-template'), template)

			// Emptied fields are the platform's default again: null in the API.
			await page.fill('#mail-sender-email', '')
			await page.fill('#mail-sender-name', '')
			await page.fill('#mail-subject', '')
			await page.fill('#mail-template', '')
			await page.click('button:has-text("Save mail")')
			await page.waitForSelector('.mail-form .notice-success', { timeout: 60_000 })
			const cleared = await readMail()
			for (const name of ['smtp_admin_email', 'smtp_sender_name', `mailer_subjects_${kind}`, `mailer_templates_${kind}_content`]) {
				assert.equal(cleared[name], null, `${name} is ${JSON.stringify(cleared[name])} after clearing it`)
			}
		} finally {
			await page.setViewportSize({ width: 1440, height: 900 })
		}
	})
}

test('the mail page shows one mail at a time, and what is typed in one is kept on another', async () => {
	await openMail('magic_link')
	await page.fill('#mail-subject', 'typed for the magic link')
	assert.equal(await page.locator('.mail-tabs a[aria-current="page"] .unsaved-dot').count(), 1, 'the mail typed in is not marked unsaved')
	await page.click('.mail-tabs a:has-text("Invite")')
	await page.waitForSelector('section.mail-kind[data-kind="invite"]', { timeout: 30_000 })
	assert.equal(await page.inputValue('#mail-subject'), '', 'the invite shows the subject typed for the magic link')
	await page.click('.mail-tabs a:has-text("Magic link")')
	await page.waitForSelector('section.mail-kind[data-kind="magic_link"]', { timeout: 30_000 })
	assert.equal(await page.inputValue('#mail-subject'), 'typed for the magic link', 'the magic link lost what was typed')
	await page.fill('#mail-subject', '')
})

test('the preview renders the template with sample data in a frame that runs and loads nothing', async () => {
	await openMail('confirmation')
	const tracker = 'https://tracker.example.test/pixel.png'
	const before = requests.length
	const history = await page.evaluate(() => window.history.length)
	await page.fill(
		'#mail-template',
		`<h2 style="color: rgb(200, 0, 0)">Hello {{ .Email }}</h2><a href="{{ .ConfirmationURL }}">confirm</a><img src="${tracker}"><script>document.body.textContent = 'a script ran'</script>`,
	)
	const frame = page.locator('iframe.mail-preview-frame')
	await frame.waitFor({ timeout: 10_000 })
	assert.equal(await frame.getAttribute('sandbox'), '', 'the preview frame may do more than show')
	const inside = page.frameLocator('iframe.mail-preview-frame')
	await inside.locator('h2').waitFor({ timeout: 10_000 })
	assert.equal(await inside.locator('h2').textContent(), 'Hello person@example.com', 'the sample address is not in the preview')
	assert.match((await inside.locator('a').getAttribute('href')) ?? '', /\/auth\/v1\/verify\?token=/, 'the link is not the sample one')
	assert.equal(await inside.locator('h2').evaluate((element: any) => getComputedStyle(element).color), 'rgb(200, 0, 0)', 'the template’s own style is not applied')
	// The script would replace the whole body with its words; its own source is
	// text of the page too, so the body is read without the script element.
	await page.waitForTimeout(500)
	assert.equal(await inside.locator('h2').count(), 1, 'a script of the template ran and replaced the page')
	assert.notEqual(((await inside.locator('h2').textContent()) ?? '').trim(), '', 'a script of the template ran')
	await page.waitForTimeout(1000)
	const fetched = requests.slice(before).filter((url) => url.startsWith('https://tracker.example.test'))
	assert.deepEqual(fetched, [], 'the preview fetched an image from outside')
	assert.ok(previewRefusals.some((text) => text.includes(tracker)), 'the browser did not say it refused the image')
	assert.equal(await page.evaluate(() => window.history.length), history, 'the preview added to the browser’s history')
	await page.fill('#mail-template', '')
})

test('a template that does not parse is the API’s message on the mail page', async () => {
	await openMail('invite')
	await page.fill('#mail-template', '<a href="{{ .ConfirmationURL }">x</a>')
	await page.click('button:has-text("Save mail")')
	const notice = page.locator('.mail-form .notice-danger')
	await notice.waitFor({ timeout: 60_000 })
	assert.match((await notice.textContent()) ?? '', /mailer_templates_invite_content is not a template GoTrue can parse/)
	assert.equal((await readMail()).mailer_templates_invite_content, null, 'a refused template was saved')
	await page.fill('#mail-template', '')
})

test('leaving with a change not saved asks first, by the router and by the browser', async () => {
	await openSettings()
	const before = await readConfig()

	// The router asks, and Stay keeps the page and what was typed.
	await page.fill('#site-url', 'https://never-saved.example.test')
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForSelector('dialog[open]:has-text("Leave without saving?")', { timeout: 30_000 })
	await page.click('dialog[open] button:has-text("Stay")')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })
	assert.equal(new URL(page.url()).pathname, settingsPath, `Stay went to ${page.url()}`)
	assert.equal(await page.inputValue('#site-url'), 'https://never-saved.example.test', 'Stay lost what was typed')

	// Leave goes where the person was going.
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForSelector('dialog[open]:has-text("Leave without saving?")', { timeout: 30_000 })
	await page.click('dialog[open] button:has-text("Leave")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}$`), { timeout: 30_000 })
	assert.deepEqual(await readConfig(), before, 'leaving without saving wrote something')

	// The browser asks too, on a reload: its own dialog, which the page can only
	// ask for and never answer.
	await openSettings()
	await page.fill('#site-url', 'https://never-saved-either.example.test')
	// The browser asks only once the page has rendered the change and holds its
	// listener, and only after a real gesture on the page.
	await page.waitForSelector('button:has-text("Save sign-in addresses"):not([disabled])', { timeout: 10_000 })
	await page.click('#site-url')
	let asked = ''
	const onDialog = (dialog: any): void => {
		asked = dialog.type()
		void dialog.dismiss()
	}
	page.on('dialog', onDialog)
	try {
		await page.reload({ timeout: 10_000 }).catch(() => undefined)
	} finally {
		page.off('dialog', onDialog)
	}
	assert.equal(asked, 'beforeunload', 'a reload with a change not saved did not ask the browser')
})

test('the secret key is revealed on the page, and found nowhere else', async () => {
	await openSettings()
	const secretRoute = `/_console/projects/${projectRef}/secret-key`

	// Nothing on the page holds the secret key before it is asked for, and the
	// answers the page read hold none of it.
	assert.equal((await page.textContent('body'))?.includes('sb_secret_'), false, 'the secret key is on the page before Reveal')
	const before = bodies.filter((body) => body.includes(secretRoute)).length
	assert.equal(before, 0, 'the secret key was asked for before Reveal')

	await page.click('.key-row:has-text("Secret") button:has-text("Reveal")')
	await page.waitForSelector('.key-row:has-text("Secret") button:has-text("Hide")', { timeout: 30_000 })
	const revealed = (await page.textContent('.key-row:has-text("Secret")')) ?? ''
	assert.match(revealed, /sb_secret_/, `the revealed key is ${revealed}`)
	// One line says what it can do, and where it belongs.
	assert.match(revealed, /passes row-level security/, 'the page does not say what the secret key can do')
	assert.match(revealed, /belongs on a server/, 'the page does not say where the secret key belongs')
	// The key is the value the row shows, which is the project's own.
	const key = (await page.textContent('.key-row:has-text("Secret") .key-text p.mono')) ?? ''
	assert.match(key, /^sb_secret_\S+$/, `the revealed key reads ${JSON.stringify(key)}`)

	// It copies, and it is in no storage the browser has.
	await page.click('.key-row:has-text("Secret") button:has-text("Copy")')
	await page.waitForSelector('.key-row:has-text("Secret") button:has-text("Copied")')
	assert.equal(String(await page.evaluate(() => window.navigator.clipboard.readText())), key, 'the secret key did not copy')
	assert.equal((await storageOf(page)).includes(key), false, 'the secret key is in browser storage')

	// Hide forgets it, and the page is what it was.
	await page.click('.key-row:has-text("Secret") button:has-text("Hide")')
	await page.waitForSelector('.key-row:has-text("Secret") button:has-text("Reveal")', { timeout: 30_000 })
	assert.equal((await page.textContent('body'))?.includes(key), false, 'Hide left the key on the page')

	// Leaving the page forgets it too, and coming back finds it hidden again.
	await page.click('.key-row:has-text("Secret") button:has-text("Reveal")')
	await page.waitForSelector('.key-row:has-text("Secret") button:has-text("Hide")', { timeout: 30_000 })
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}$`), { timeout: 30_000 })
	// The router moves the address before it renders the next page: a step back
	// taken before the settings page is gone never leaves it.
	await page.waitForSelector('h1:has-text("settings")', { state: 'detached', timeout: 30_000 })
	await page.goBack()
	await page.waitForSelector('h1:has-text("settings")', { timeout: 30_000 })
	// The page reads the project again on the way back, and the keys with it: on
	// a loaded machine that is the same wait openSettings gives it.
	await page.waitForFunction(() => !(document.body?.innerText ?? '').includes('Reading the project'), undefined, {
		timeout: 60_000,
	})
	await page.waitForSelector('.key-row:has-text("Secret") button:has-text("Reveal")', { timeout: 60_000 })
	assert.equal((await page.textContent('body'))?.includes(key), false, 'the key came back with the page')

	// The answers the page read hold the key in exactly one of them: the route
	// that was asked for it, once per Reveal.
	const asked = bodies.filter((body) => body.includes(key))
	assert.equal(asked.length, 2, `${asked.length} answers held the secret key, want the two Reveals`)
	for (const answer of asked) {
		assert.match(answer, new RegExp(`^${consoleOrigin}${secretRoute}`), `an answer other than the key's route held it: ${answer.slice(0, 120)}`)
		assert.equal(JSON.parse(answer.slice(answer.indexOf('{'))).api_key, key, 'the key’s answer holds more than the key')
	}
	// The proxy's own api-keys answer never carries it.
	const keys = bodies.filter((body) => body.includes('/api/v1/projects/') && body.includes('/api-keys'))
	assert.ok(keys.length > 0, 'the page never read the keys')
	for (const answer of keys) assert.equal(answer.includes('sb_secret_'), false, `the api-keys answer holds the secret key: ${answer.slice(0, 200)}`)
})

test('a function secret is added, read by a function, replaced and removed', async () => {
	await deployTheFunction()
	await openSettings()
	assert.equal((await readSecrets()).some((secret) => secret.name === theSecret), false, `${theSecret} is there before the page wrote it`)

	// The dialog takes a name and a value, and the value is a textarea.
	await page.click('button:has-text("Add secret")')
	await page.waitForSelector('dialog[open]:has-text("Add a secret")', { timeout: 30_000 })
	assert.equal(await page.locator('dialog[open] #secret-value').evaluate((element: Element) => element.tagName), 'TEXTAREA', 'the value is not a textarea')
	await page.fill('dialog[open] #secret-name', theSecret)
	await page.fill('dialog[open] #secret-value', firstValue)
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('.notice-success:has-text("A function picks it up within seconds")', { timeout: 60_000 })
	await page.waitForSelector(`.secret-list .secret-name:has-text("${theSecret}")`, { timeout: 30_000 })

	// The API has the name and the digest, never the value.
	const written = (await readSecrets()).find((secret) => secret.name === theSecret)
	assert.ok(written !== undefined, `${theSecret} is not in the API's list`)
	assert.equal(written.value, `sha256:${createHash('sha256').update(firstValue).digest('hex')}`, 'the digest is not the value’s')
	assert.ok(written.updated_at !== undefined && written.updated_at !== '', 'the secret carries no write time')
	assert.equal((await page.textContent('.secret-list'))?.includes(firstValue), false, 'the value is on the page')
	// The value is in no answer the page read but the write itself, and in no
	// storage.
	const pageBodies = bodies.filter((body) => body.includes(firstValue))
	for (const answer of pageBodies) {
		assert.match(answer, /\/api\/v1\/projects\/[a-z0-9]{20}\/secrets$/, `an answer other than the write held the value: ${answer.slice(0, 120)}`)
	}

	// The function reads it, which is the only proof the value reached the
	// runtime.
	await untilTrue(async () => {
		assert.equal(await invokeTheFunction(), firstValue, `the function answers ${JSON.stringify(await invokeTheFunction())}`)
	}, 60_000, 'the function did not read the secret the page wrote')

	// A second write of the same name says it replaces the value, and it does. The
	// dialog opens empty: the value of the first write is not kept anywhere.
	await page.click('button:has-text("Add secret")')
	await page.waitForSelector('dialog[open]:has-text("Add a secret")', { timeout: 30_000 })
	assert.equal(await page.inputValue('dialog[open] #secret-value'), '', 'the dialog kept the value of the last secret')
	assert.equal(await page.inputValue('dialog[open] #secret-name'), '', 'the dialog kept the name of the last secret')
	await page.fill('dialog[open] #secret-name', theSecret)
	await page.waitForSelector('dialog[open] .notice-info:has-text("replaces its value")', { timeout: 10_000 })
	await page.fill('dialog[open] #secret-value', secondValue)
	await page.click('dialog[open] button:has-text("Replace secret")')
	await page.waitForSelector('.notice-success:has-text("A function picks it up within seconds")', { timeout: 60_000 })
	await untilTrue(async () => {
		assert.equal(await invokeTheFunction(), secondValue, `the function answers ${JSON.stringify(await invokeTheFunction())}`)
	}, 60_000, 'the function did not read the replaced value')

	// The API refuses a name it will not take, as it says it.
	await page.click('button:has-text("Add secret")')
	await page.waitForSelector('dialog[open]:has-text("Add a secret")', { timeout: 30_000 })
	await page.fill('dialog[open] #secret-name', 'SUPABASE_REFUSED')
	await page.fill('dialog[open] #secret-value', 'a value')
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('dialog[open] .notice-danger', { timeout: 30_000 })
	assert.match((await page.textContent('dialog[open] .notice-danger')) ?? '', /cannot start with SUPABASE_/, 'the refusal is not the API’s')
	await page.fill('dialog[open] #secret-name', 'not-a-variable')
	await page.click('dialog[open] button[type="submit"]')
	await page.waitForSelector('dialog[open] .notice-danger:has-text("must be a variable name")', { timeout: 30_000 })
	await page.click('dialog[open] button:has-text("Cancel")')

	// Remove asks by a dialog that names the secret, and Keep it changes nothing.
	await page.click(`.secret-list li:has(.secret-name:has-text("${theSecret}")) button:has-text("Remove")`)
	await page.waitForSelector(`dialog[open]:has-text("Remove ${theSecret}?")`, { timeout: 30_000 })
	await page.click('dialog[open] button:has-text("Keep it")')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })
	assert.ok((await readSecrets()).some((secret) => secret.name === theSecret), 'Keep it removed the secret')

	await page.click(`.secret-list li:has(.secret-name:has-text("${theSecret}")) button:has-text("Remove")`)
	await page.waitForSelector(`dialog[open]:has-text("Remove ${theSecret}?")`, { timeout: 30_000 })
	await page.click(`dialog[open] button:has-text("Remove ${theSecret}")`)
	await page.waitForSelector(`.secret-list .secret-name:has-text("${theSecret}")`, { state: 'detached', timeout: 60_000 })
	assert.equal((await readSecrets()).some((secret) => secret.name === theSecret), false, 'the API still has the secret')
	await untilTrue(async () => {
		assert.equal(await invokeTheFunction(), 'unset', `the function still answers ${JSON.stringify(await invokeTheFunction())}`)
	}, 60_000, 'the function still reads the removed secret')
})

test('the delete is here, with the dialog where the name is typed', async () => {
	await openSettings()
	const card = page.locator(`section.card-danger:has-text("Delete ${projectName}")`)
	assert.equal(await card.count(), 1, 'the delete is not on the settings page')
	// What goes with it is said.
	const said = (await card.textContent()) ?? ''
	assert.match(said, /the database, the files, the functions and the site/i, `the card says ${said}`)

	await card.locator(`button:has-text("Delete ${projectName}")`).click()
	await page.waitForSelector(`dialog[open]:has-text("Delete ${projectName}?")`, { timeout: 30_000 })
	const submit = page.locator('dialog[open] button[type="submit"]')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with nothing typed')
	await page.fill('dialog[open] #confirm-name', 'not the name')
	assert.equal(await submit.isDisabled(), true, 'the delete is enabled with another name')
	assert.match((await page.textContent('dialog[open]')) ?? '', /the database, the files, the functions and the site/i, 'the dialog does not say what goes with it')
	await page.click('dialog[open] button:has-text("Keep it")')
	await page.waitForSelector('dialog[open]', { state: 'detached', timeout: 30_000 })

	// The delete is on this page only: the overview has no second place for it.
	await page.click('.menu-entry:has-text("Overview")')
	await page.waitForURL(new RegExp(`/projects/${projectRef}$`), { timeout: 30_000 })
	await page.waitForSelector('h1:has-text("settings")', { state: 'detached', timeout: 30_000 })
	await page.waitForSelector('h1')
	assert.equal((await page.textContent('body'))?.includes(`Delete ${projectName}`), false, 'the overview still offers the delete')
})

async function everyTargetFitsAFinger(selector: string): Promise<void> {
	const heights = await page.locator(selector).evaluateAll((all: Element[]) => all.map((each) => each.getBoundingClientRect().height))
	assert.ok(heights.length > 0, `nothing is ${selector}`)
	for (const height of heights) assert.ok(height >= 44, `one of ${selector} is ${height} px tall, under the 44 a finger needs`)
}

test('the settings page at 390 px does not scroll sideways, and its dialogs fit', async () => {
	await page.setViewportSize({ width: 390, height: 844 })
	try {
		await openSettings()
		const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
		assert.ok(overflow <= 0, `the settings page scrolls sideways by ${overflow} px`)
		// Every target is at least 44 px, and the menu is the one that opens them.
		await page.click('.menu-toggle')
		await everyTargetFitsAFinger('.menu-entry')
		await page.click('.menu-toggle')
		await everyTargetFitsAFinger('.project-body button, .project-body input:not([type="file"]), .project-body textarea, .project-body label.button')
		// A dialog fits the screen it is opened on.
		await page.click('button:has-text("Add secret")')
		await page.waitForSelector('dialog[open]', { timeout: 30_000 })
		const box = await page.locator('dialog[open]').boundingBox()
		assert.ok(box !== null && box.width <= 390 && box.x >= 0, `the dialog is ${JSON.stringify(box)} at 390 px`)
		await page.click('dialog[open] button:has-text("Cancel")')
	} finally {
		await page.setViewportSize({ width: 1440, height: 900 })
	}
})

test('the page is shot at both widths and both schemes, and nothing logged an error', async () => {
	await signIn()
	for (const width of [1440, 390]) {
		for (const scheme of ['dark', 'light'] as const) {
			await page.setViewportSize({ width, height: 900 })
			await page.emulateMedia({ colorScheme: scheme })
			await openSettings()
			await page.waitForTimeout(500)
			await page.screenshot({ path: join(shots, `settings-${width}-${scheme}.png`), fullPage: true })
		}
	}
	await page.emulateMedia({ colorScheme: 'dark' })
	await page.setViewportSize({ width: 1440, height: 900 })

	assert.deepEqual(errors, [], `the page logged errors:\n${errors.join('\n')}`)
	// The browser writes a notice for every answer outside 2xx: the session
	// route's 401 to a page nobody signed in to, and the refusals this file
	// asked for on purpose.
	const unexpected = notices.filter((notice) => !/status of (400|401|404)/.test(notice))
	assert.deepEqual(unexpected, [], `the browser complained about something else:\n${unexpected.join('\n')}`)
	// No host but the console's and the project's own was reached.
	for (const url of requests) {
		const allowed = url.startsWith(consoleOrigin) || url.startsWith(projectBrowserOrigin) || url.startsWith('data:')
		assert.ok(allowed, `the page reached ${url}`)
	}
})
