// The console driven over HTTP with a cookie jar: the whole loop through the
// forms, and the CLI with a token made on the access tokens page.

import assert from 'node:assert/strict'
import { mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli } from '../src/cli.ts'
import { Browser, consoleCredentials, liveConsoleTokens, signIn } from '../src/console.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const { cliProfile, platformToken } = suiteContext()
const credentials = consoleCredentials()

// The project this file creates through the form, deleted through the form too.
// A unique name keeps two runs from colliding.
const projectName = `console-${Date.now()}`

const organizationSlug = 'personal'

test('a wrong password is refused with the sign-in page and no session', async () => {
	const browser = new Browser()
	const page = await browser.get('/sign-in')
	assert.equal(page.status, 200, `GET /sign-in answered ${page.status}`)
	const answer = await browser.post('/sign-in', {
		csrf: browser.csrf(page.body),
		email: credentials.email,
		password: 'definitely not the password',
	})
	assert.equal(answer.status, 401, `a wrong password answered ${answer.status}`)
	assert.match(answer.body, /the email or the password is not correct/)
	assert.equal(browser.cookie('sibilla_session'), undefined, 'a refused sign-in set a session cookie')
})

test('a form posted without the forgery token is refused', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)
	const answer = await browser.post('/access-tokens', { name: 'no forgery token' })
	assert.equal(answer.status, 403, `a form without the token answered ${answer.status}:\n${answer.body}`)
	assert.match(answer.body, /cross-site request forgery/)
})

test('the console signs in, shows the organization and creates a project that becomes healthy', async () => {
	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	const organizations = await browser.get('/organizations')
	assert.equal(organizations.status, 200, `GET /organizations answered ${organizations.status}`)
	assert.match(organizations.body, /Personal/, 'the organization list does not show the organization')

	const projectsPath = `/organizations/${organizationSlug}/projects`
	const before = await browser.get(projectsPath)
	assert.equal(before.status, 200, `GET ${projectsPath} answered ${before.status}`)

	const created = await browser.post(projectsPath, {
		csrf: browser.csrf(before.body),
		name: projectName,
	})
	assert.equal(created.status, 303, `creating the project answered ${created.status}:\n${created.body}`)
	const projectPath = created.location ?? ''
	assert.ok(projectPath.startsWith('/projects/'), `the create redirected to ${projectPath}`)

	// The project page polls itself only on reload: the suite reloads it until
	// the status is healthy, with a deadline that names the last status seen.
	const deadline = Date.now() + 20 * 60 * 1000
	let shown = await browser.get(projectPath)
	let status = 'unknown'
	while (Date.now() < deadline) {
		const match = /\(([A-Z_]+)\)/.exec(shown.body)
		status = match?.[1] ?? 'unknown'
		if (status === 'ACTIVE_HEALTHY') break
		assert.notEqual(status, 'INIT_FAILED', `the project failed to install:\n${shown.body}`)
		await new Promise((resolve) => setTimeout(resolve, 5000))
		shown = await browser.get(projectPath)
	}
	assert.equal(status, 'ACTIVE_HEALTHY', `the project page still shows ${status} after 20 minutes`)

	// The publishable key is on the page and it answers the project's auth.
	const keyMatch = /(sb_publishable_[A-Za-z0-9_-]+)/.exec(shown.body)
	assert.ok(keyMatch !== null, `the project page shows no publishable key:\n${shown.body}`)
	const publishableKey = keyMatch[1] ?? ''
	const ref = projectPath.split('/').at(-1) ?? ''
	assert.equal(ref.length, 20, `the ref ${ref} is not 20 letters`)

	const health = await fetch(`${target().projectUrl(ref)}/auth/v1/health`, {
		headers: { apikey: publishableKey, Authorization: `Bearer ${publishableKey}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(health.status, 200, `GET /auth/v1/health with the publishable key answered ${health.status}`)

	// A token made through the console works with the CLI.
	const tokensPage = await browser.get('/access-tokens')
	const tokenName = `console-e2e-${Date.now()}`
	const made = await browser.post('/access-tokens', {
		csrf: browser.csrf(tokensPage.body),
		name: tokenName,
	})
	assert.equal(made.status, 303, `creating the token answered ${made.status}:\n${made.body}`)

	const shownTokens = await browser.get('/access-tokens')
	const tokenMatch = /(sbp_[0-9a-f]{40})/.exec(shownTokens.body)
	assert.ok(tokenMatch !== null, `the new token is not shown:\n${shownTokens.body}`)
	const accessToken = tokenMatch[1] ?? ''

	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-console-'))
	const listed = cli(['projects', 'list', '--output-format', 'json'], {
		profile: cliProfile,
		token: accessToken,
		workdir,
	})
	assert.equal(listed.status, 0, `projects list with the console token exited ${listed.status}:\n${listed.output}`)
	assert.match(listed.output, new RegExp(ref), `the CLI does not list project ${ref}:\n${listed.output}`)

	// Revoking it through the form makes the CLI refuse.
	const revokeId = browser.link(shownTokens.body, /action="\/access-tokens\/([^"/]+)\/revoke"/)
	const revoked = await browser.post(`/access-tokens/${revokeId}/revoke`, {
		csrf: browser.csrf(shownTokens.body),
	})
	assert.equal(revoked.status, 303, `revoking the token answered ${revoked.status}:\n${revoked.body}`)

	const refused = cli(['projects', 'list', '--output-format', 'json'], {
		profile: cliProfile,
		token: accessToken,
		workdir,
	})
	assert.notEqual(refused.status, 0, `the CLI still accepts the revoked token:\n${refused.output}`)
	assert.match(refused.output, /the access token is not valid/, `the failure is not the platform refusing:\n${refused.output}`)

	// Deleting asks first, then removes the project.
	const confirm = await browser.get(`/organizations/${organizationSlug}/projects/${ref}/delete`)
	assert.equal(confirm.status, 200, `the delete confirmation answered ${confirm.status}`)
	assert.match(confirm.body, /cannot be undone/, 'the confirmation page does not warn')
	const deleted = await browser.post(`/organizations/${organizationSlug}/projects/${ref}/delete`, {
		csrf: browser.csrf(confirm.body),
	})
	assert.equal(deleted.status, 303, `deleting answered ${deleted.status}:\n${deleted.body}`)

	// The project goes down in the background, so the list is reloaded until it
	// is gone.
	const deleteDeadline = Date.now() + 15 * 60 * 1000
	let after = await browser.get(projectsPath)
	while (after.body.includes(ref)) {
		assert.ok(Date.now() < deleteDeadline, `the project is still in the list after 15 minutes:\n${after.body}`)
		await new Promise((resolve) => setTimeout(resolve, 5000))
		after = await browser.get(projectsPath)
	}

	// Signing out brings the sign-in page back and revokes the token behind the
	// session: a forgotten revoke would leave a working token in the database.
	const organizationsPage = await browser.get('/organizations')
	const beforeSignOut = await liveConsoleTokens(platformToken)
	const signedOut = await browser.post('/sign-out', { csrf: browser.csrf(organizationsPage.body) })
	assert.equal(signedOut.status, 303, `signing out answered ${signedOut.status}`)
	assert.equal(signedOut.location, '/sign-in', `signing out redirected to ${String(signedOut.location)}`)

	const afterSignOut = await liveConsoleTokens(platformToken)
	assert.equal(afterSignOut, beforeSignOut - 1, `signing out left ${afterSignOut} live console tokens, it started with ${beforeSignOut}`)

	const afterwards = await browser.get('/organizations')
	assert.equal(afterwards.status, 303, `after signing out GET /organizations answered ${afterwards.status}`)
	assert.equal(afterwards.location, '/sign-in', 'after signing out the console did not send us to the sign-in page')
	assert.match((await browser.get('/sign-in')).body, /Sign in/, 'the sign-in page is not there')
	assert.equal(browser.cookie('sibilla_session'), undefined, 'the session cookie survives signing out')
})
