// The console over HTTP, the way its application calls it: the JSON routes, the
// allow list of the platform API, and the headers every answer carries.
// console-app.test.ts drives the application itself, in a browser.

import assert from 'node:assert/strict'
import { mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli } from '../src/cli.ts'
import { Browser, consoleCredentials, liveConsoleTokens, signIn } from '../src/console.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const { platformToken } = suiteContext()
const credentials = consoleCredentials()

// The project this file creates through the route, deleted through it too. A
// unique name keeps two runs from colliding.
const projectName = `console-${Date.now()}`

type Project = { ref: string; name: string; status: string }
type Key = { name: string; type: string; api_key: string | null }

// projectByRef reads a project the way a page of the application does.
async function projectByRef(browser: Browser, ref: string): Promise<Project> {
	const answer = await browser.call('GET', `/api/v1/projects/${ref}`)
	assert.equal(answer.status, 200, `GET the project answered ${answer.status}:\n${answer.body}`)
	return JSON.parse(answer.body) as Project
}

test('a wrong password is refused with the API message and no session', async () => {
	const browser = new Browser()
	const answer = await browser.call('POST', '/_console/sign-in', { email: credentials.email, password: 'definitely not the password' })
	assert.equal(answer.status, 401, `a wrong password answered ${answer.status}:\n${answer.body}`)
	assert.match(answer.body, /the email or the password is not correct/)
	assert.equal(browser.cookie('sibilla_session'), undefined, 'a refused sign-in set a session cookie')
	assert.equal((await browser.get('/_console/session')).status, 401, 'a refused sign-in left a session behind')
})

test('six wrong passwords lock an email with a 429 and Retry-After, and another email still signs in', async () => {
	// An email nobody has locks like a real one, and leaves the suite's own alone.
	const locked = `locked-${Date.now()}@sibilla.localhost`
	const browser = new Browser()
	for (let attempt = 1; attempt <= 5; attempt++) {
		const answer = await browser.call('POST', '/_console/sign-in', { email: locked, password: 'not the password' })
		assert.equal(answer.status, 401, `wrong password ${attempt} answered ${answer.status}:\n${answer.body}`)
	}
	const sixth = await browser.call('POST', '/_console/sign-in', { email: locked, password: 'not the password' })
	assert.equal(sixth.status, 429, `the sixth answered ${sixth.status}:\n${sixth.body}`)
	const retryAfter = Number(sixth.headers.get('retry-after'))
	assert.ok(retryAfter > 800 && retryAfter <= 900, `Retry-After is ${sixth.headers.get('retry-after')}, want about 900`)
	assert.match(sixth.body, /too many failed sign-ins for this email: try again in 15 minutes/)
	assert.equal(browser.cookie('sibilla_session'), undefined, 'a locked sign-in set a session cookie')

	await signIn(new Browser(), credentials.email, credentials.password)
})

test('a write without the forgery token or from another origin is refused', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	// The session's own cookie and the right origin, and no forgery token: the
	// token is the one thing a browser reads from the session, and it is what
	// keeps another site's page from writing with this person's session.
	const withoutToken = await fetch(`${target().consoleUrl}/api/v1/projects`, {
		method: 'POST',
		headers: {
			Origin: target().consolePublicUrl,
			'Content-Type': 'application/json',
			Cookie: `sibilla_session=${browser.cookie('sibilla_session') ?? ''}`,
		},
		body: JSON.stringify({ name: 'no forgery token', organization_slug: 'personal' }),
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(withoutToken.status, 403, `a write without the token answered ${withoutToken.status}`)
	assert.match(await withoutToken.text(), /forgery token/)

	// The application's own route, with the session's token but from another site.
	const foreign = await browser.call(
		'POST',
		'/api/v1/projects',
		{ name: 'sneaky', organization_slug: 'personal' },
		'https://evil.example',
	)
	assert.equal(foreign.status, 403, `a write from another origin answered ${foreign.status}:\n${foreign.body}`)
	assert.match(foreign.body, /console's own page/, 'the refusal does not say why')
})

test('the console signs in, creates a project that becomes healthy, and deletes it', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	const session = await browser.session()
	assert.equal(session.email, credentials.email, 'the session names another address')
	assert.ok(session.csrf !== '', 'the session carries no forgery token')

	const organizations = await browser.call('GET', '/api/v1/organizations')
	assert.equal(organizations.status, 200, `GET the organizations answered ${organizations.status}`)
	assert.match(organizations.body, /Personal/, 'the organization list does not show the organization')

	const created = await browser.call('POST', '/api/v1/projects', { name: projectName, organization_slug: 'personal' })
	assert.equal(created.status, 201, `creating the project answered ${created.status}:\n${created.body}`)
	const project = JSON.parse(created.body) as Project
	assert.equal(project.ref.length, 20, `the ref ${project.ref} is not 20 letters`)

	// The page polls, so the suite asks until the project is healthy, with a
	// deadline that names the last status seen.
	const deadline = Date.now() + 20 * 60 * 1000
	let status = project.status
	while (Date.now() < deadline) {
		const shown = await projectByRef(browser, project.ref)
		status = shown.status
		if (status === 'ACTIVE_HEALTHY') break
		assert.notEqual(status, 'INIT_FAILED', `the project failed to install`)
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
	assert.equal(status, 'ACTIVE_HEALTHY', `the project is still ${status} after 20 minutes`)

	// The keys: the publishable one is there and the secret one never reaches
	// the browser, whatever the API answered.
	const keys = await browser.call('GET', `/api/v1/projects/${project.ref}/api-keys?reveal=true`)
	assert.equal(keys.status, 200, `the keys answered ${keys.status}:\n${keys.body}`)
	const list = JSON.parse(keys.body) as Key[]
	const publishable = list.find((key) => key.type === 'publishable')?.api_key ?? ''
	assert.match(publishable, /^sb_publishable_/, `the answer holds no publishable key:\n${keys.body}`)
	assert.ok(!list.some((key) => key.type === 'secret'), `a secret key came back:\n${keys.body}`)
	assert.ok(!keys.body.includes('sb_secret_'), 'a secret key reached the browser')
	assert.ok(!keys.body.includes('service_role'), 'the legacy service_role key reached the browser')

	const health = await fetch(`${target().projectUrl(project.ref)}/auth/v1/health`, {
		headers: { apikey: publishable, Authorization: `Bearer ${publishable}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(health.status, 200, `GET /auth/v1/health with the publishable key answered ${health.status}`)

	// A token made through the console's own route works with the CLI, and stops
	// working when the route revokes it. The browser drives the page itself:
	// console-app.test.ts is where the dialog and its notice are.
	const made = await browser.call('POST', '/api/platform/access-tokens', {
		name: `console-e2e-${Date.now()}`,
		expires_in_hours: 0,
	})
	assert.equal(made.status, 201, `creating the token answered ${made.status}:\n${made.body}`)
	const issued = JSON.parse(made.body) as { id: string; access_token: string }
	assert.match(issued.access_token, /^sbp_/, `the create answer holds no plaintext:\n${made.body}`)

	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-console-'))
	const listed = cli(['projects', 'list', '--output-format', 'json'], { token: issued.access_token, workdir })
	assert.equal(listed.status, 0, `projects list with the console token exited ${listed.status}:\n${listed.output}`)
	assert.match(listed.output, new RegExp(project.ref), `the CLI does not list project ${project.ref}:\n${listed.output}`)

	const revoked = await browser.call('DELETE', `/api/platform/access-tokens/${issued.id}`)
	assert.equal(revoked.status, 200, `revoking the token answered ${revoked.status}:\n${revoked.body}`)

	const refused = cli(['projects', 'list', '--output-format', 'json'], { token: issued.access_token, workdir })
	assert.notEqual(refused.status, 0, `the CLI still accepts the revoked token:\n${refused.output}`)
	assert.match(refused.output, /the access token is not valid/, `the failure is not the platform refusing:\n${refused.output}`)

	// Deleting goes through the route the page's dialog calls, and the project
	// goes down in the background.
	const deleted = await browser.call('DELETE', `/api/v1/projects/${project.ref}`)
	assert.equal(deleted.status, 200, `deleting answered ${deleted.status}:\n${deleted.body}`)

	const deleteDeadline = Date.now() + 15 * 60 * 1000
	let gone = false
	while (Date.now() < deleteDeadline) {
		const answer = await browser.call('GET', `/api/v1/projects/${project.ref}`)
		if (answer.status === 404) {
			gone = true
			break
		}
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
	assert.ok(gone, `the project is still there after 15 minutes`)

	// Signing out revokes the token behind the session: a forgotten revoke would
	// leave a working token in the database.
	const beforeSignOut = await liveConsoleTokens(platformToken)
	const signedOut = await browser.call('POST', '/_console/sign-out')
	assert.equal(signedOut.status, 200, `signing out answered ${signedOut.status}:\n${signedOut.body}`)

	const afterSignOut = await liveConsoleTokens(platformToken)
	assert.equal(afterSignOut, beforeSignOut - 1, `signing out left ${afterSignOut} live console tokens, it started with ${beforeSignOut}`)

	const afterwards = await browser.get('/_console/session')
	assert.equal(afterwards.status, 401, `after signing out the session route answered ${afterwards.status}`)
	assert.equal(browser.cookie('sibilla_session'), undefined, 'the session cookie survives signing out')
})

test('the pages the application replaced redirect to it, and every page is the application\'s', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	for (const path of ['/organizations', '/organizations/personal/projects']) {
		const answer = await browser.get(path)
		// 303 and not 301: a browser keeps a permanent redirect forever, and the
		// page moves again as soon as a task moves it.
		assert.equal(answer.status, 303, `GET ${path} answered ${answer.status}, want a 303`)
		assert.equal(answer.location, '/projects', `GET ${path} redirects to ${String(answer.location)}`)
	}

	const application = await browser.get('/projects')
	assert.equal(application.status, 200, `GET /projects answered ${application.status}`)
	assert.match(application.body, /<div id="root">/, 'the application is not served')
	assert.equal(application.headers.get('cache-control'), 'no-store', 'the application is cached')

	// Site and access tokens are the application's pages now, so the server
	// answers its entry point for both and the router renders them.
	for (const path of ['/access-tokens', `/projects/${suiteContext().projectRef}/site`]) {
		const page = await browser.get(path)
		assert.equal(page.status, 200, `GET ${path} answered ${page.status}`)
		assert.match(page.body, /<div id="root">/, `GET ${path} is not the application`)
	}
})

test('a Studio section the menu does not have is refused before the API is called', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	const answer = await browser.get(`/projects/${suiteContext().projectRef}/studio?section=settings`)
	assert.equal(answer.status, 400, `an unknown section answered ${answer.status}`)
	assert.match(answer.body, /database, sql, policies, users, storage, functions and realtime/, 'the refusal does not list the sections')
})

test('every answer carries the console’s headers, and nothing an application script can run', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	for (const path of ['/projects', '/sign-in', '/_console/session', '/api/v1/projects', '/access-tokens']) {
		const answer = await browser.get(path)
		const policy = answer.headers.get('content-security-policy') ?? ''
		assert.match(policy, /default-src 'self'/, `GET ${path} has no default-src of its own`)
		assert.ok(!policy.includes('unsafe-inline'), `GET ${path} allows inline script`)
		assert.ok(!policy.includes('unsafe-eval'), `GET ${path} allows eval`)
		assert.match(policy, /frame-src https:\/\/\*\.studio\./, `GET ${path} frames no Studio host`)
		assert.match(policy, /frame-ancestors 'none'/, `GET ${path} can be framed`)
		assert.equal(answer.headers.get('x-frame-options'), 'DENY', `GET ${path} has no X-Frame-Options`)
		assert.equal(answer.headers.get('x-content-type-options'), 'nosniff', `GET ${path} is not nosniff`)
		assert.equal(answer.headers.get('referrer-policy'), 'no-referrer', `GET ${path} names a referrer`)
	}
})
