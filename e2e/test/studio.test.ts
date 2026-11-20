// Each project's Studio behind the console session: the console hands over a
// one-time ticket, the Studio host turns it into a cookie of its own, and the
// page and its own API answer from there. One cookie jar per host, no browser.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test from 'node:test'
import { Browser, consoleCredentials, signIn } from '../src/console.ts'
import { apiUrl, cacheDir, platformToken, repoRoot, suiteContext } from '../src/env.ts'
import { Studio, envoyPassword, studioLink, studioOrigin } from '../src/studio.ts'

const { projectRef } = suiteContext()
const credentials = consoleCredentials()

// followHandOff walks the redirects a browser would: the console route, the
// Studio host's enter, and whatever Studio answers with.
async function followHandOff(console: Browser, studio: Studio): Promise<{ status: number; body: string; url: string }> {
	const link = await console.get(studioLink(projectRef))
	assert.equal(link.status, 303, `the console's Studio route answered ${link.status}:\n${link.body}`)
	const handOff = link.location ?? ''
	assert.ok(handOff.startsWith(`${studioOrigin(projectRef)}/_sibilla/enter?ticket=`), `the console redirected to ${handOff}`)

	let url = handOff
	for (let hop = 0; hop < 5; hop++) {
		const path = url.slice(studioOrigin(projectRef).length) || '/'
		const answer = await studio.get(path)
		if (answer.status === 200) return { status: answer.status, body: answer.body, url }
		assert.ok(
			answer.status >= 300 && answer.status < 400,
			`the Studio host answered ${answer.status} for ${path}:\n${answer.body}`,
		)
		url = new URL(answer.location ?? '/', studioOrigin(projectRef)).toString()
	}
	throw new Error(`the hand-off did not land on a page, last URL ${url}`)
}

// studioQuery runs SQL the way Studio's own SQL editor does: the query and
// disable_statement_timeout posted to the pg-meta route of the Studio host with
// the session cookie. The route is Studio's, not ours.
async function studioQuery(studio: Studio, sql: string): Promise<{ status: number; rows: unknown }> {
	const answer = await studio.postJson('/api/platform/pg-meta/default/query', {
		query: sql,
		disable_statement_timeout: false,
	})
	const rows = (() => {
		try {
			return JSON.parse(answer.body) as unknown
		} catch {
			return null
		}
	})()
	return { status: answer.status, rows }
}

test('the console opens the project’s Studio with no second login', async () => {
	const console = new Browser()
	await signIn(console, credentials.email, credentials.password)

	const projectPage = await console.get(`/projects/${projectRef}`)
	assert.equal(projectPage.status, 200, `the project page answered ${projectPage.status}`)
	assert.match(projectPage.body, new RegExp(`href="${studioLink(projectRef)}"`), 'the project page has no Open Studio link')

	const studio = new Studio(studioOrigin(projectRef))
	const landed = await followHandOff(console, studio)
	assert.equal(landed.url, `${studioOrigin(projectRef)}/project/default`, `the hand-off landed on ${landed.url}`)
	assert.match(landed.body, /<html/i, 'the Studio page is not HTML')
	assert.ok(landed.body.length > 1000, `the Studio page is only ${landed.body.length} bytes`)
	assert.equal(studio.cookie('sibilla_studio') === undefined, false, 'the Studio host set no session cookie')
})

test('Studio runs a query through its own API and the answer is 42', async () => {
	const console = new Browser()
	await signIn(console, credentials.email, credentials.password)
	const studio = new Studio(studioOrigin(projectRef))
	await followHandOff(console, studio)

	// 42 appears nowhere in the query, so a row holding 42 can only come from
	// the database.
	const { status, rows } = await studioQuery(studio, 'select 6 * 7 as answer')
	assert.equal(status, 200, `the Studio query route answered ${status}: ${JSON.stringify(rows)}`)
	const first = Array.isArray(rows) ? (rows[0] as Record<string, unknown> | undefined) : undefined
	assert.ok(first !== undefined, `the answer is not a list of rows: ${JSON.stringify(rows)}`)
	assert.equal(String(first.answer), '42', `the answer row is ${JSON.stringify(first)}`)
})

test('no Studio answer carries the basic auth password or a WWW-Authenticate', async () => {
	const password = envoyPassword(projectRef)
	assert.ok(password.length >= 8, `the Envoy password is ${JSON.stringify(password)}`)

	const console = new Browser()
	await signIn(console, credentials.email, credentials.password)
	const studio = new Studio(studioOrigin(projectRef))
	const seen: string[] = []
	const watch = (label: string, answer: { status: number; body: string; headers: Headers }) => {
		const challenge = answer.headers.get('www-authenticate')
		if (challenge !== null) seen.push(`${label} sent WWW-Authenticate: ${challenge}`)
		if (answer.body.includes(password)) seen.push(`${label} (${answer.status}) has the password in its body`)
	}

	const link = await console.get(studioLink(projectRef))
	watch('the console Studio route', link)
	const handOff = link.location ?? ''
	const enter = await studio.get(handOff.slice(studioOrigin(projectRef).length))
	watch('the enter', enter)
	watch('the root redirect', await studio.get('/'))
	watch('the Studio page', await studio.get('/project/default'))
	watch('a Studio asset', await studio.get('/api/platform/profile'))
	watch('the Studio query route', await studio.postJson('/api/platform/pg-meta/default/query', {
		query: 'select 1 as one',
		disable_statement_timeout: false,
	}))

	assert.deepEqual(seen, [], seen.join('; '))
	// The console's own answers must not carry it either.
	assert.ok(!link.body.includes(password), 'the console page has the basic auth password')
})

test('the same ticket a second time is refused', async () => {
	const console = new Browser()
	await signIn(console, credentials.email, credentials.password)
	const studio = new Studio(studioOrigin(projectRef))

	const link = await console.get(studioLink(projectRef))
	const path = (link.location ?? '').slice(studioOrigin(projectRef).length)
	assert.match(path, /^\/_sibilla\/enter\?ticket=/, `the console redirected to ${link.location}`)

	const first = await studio.get(path)
	assert.equal(first.status, 303, `the first redeem answered ${first.status}`)
	const second = await studio.get(path)
	assert.equal(second.status, 403, `the same ticket answered ${second.status} the second time`)
})

test('a forged Studio cookie gets 403', async () => {
	const studio = new Studio(studioOrigin(projectRef))
	const answer = await studio.get('/project/default')
	assert.equal(answer.status, 403, `a request with no cookie answered ${answer.status}`)

	const forged = await fetch(`${studioOrigin(projectRef)}/project/default`, {
		headers: { Cookie: 'sibilla_studio=forged-session-id' },
		redirect: 'manual',
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(forged.status, 403, `a forged cookie answered ${forged.status}`)
})

test('a user of another organization cannot get a Studio ticket', async () => {
	const outsider = bootstrapOutsider()
	const response = await fetch(`${apiUrl}/platform/projects/${projectRef}/studio-ticket`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${outsider}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(response.status, 404, `the ticket route answered ${response.status} for an outsider`)
})

test('signing out of the console ends the Studio session within 30 seconds', async () => {
	const console = new Browser()
	await signIn(console, credentials.email, credentials.password)
	const studio = new Studio(studioOrigin(projectRef))
	await followHandOff(console, studio)

	const before = await studio.get('/project/default')
	assert.equal(before.status, 200, `the Studio page answered ${before.status} before signing out`)

	const organizations = await console.get('/organizations')
	const signedOut = await console.post('/sign-out', { csrf: console.csrf(organizations.body) })
	assert.equal(signedOut.status, 303, `signing out answered ${signedOut.status}`)

	// The check is cached for at most 30 seconds, so the page must be refused by
	// then. A little slack on top of the window, not a retry that hides a
	// broken check.
	const deadline = Date.now() + 40_000
	let last = 0
	while (Date.now() < deadline) {
		const answer = await studio.get('/project/default')
		last = answer.status
		if (last === 403) break
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	assert.equal(last, 403, `the Studio page still answered ${last} 40 seconds after signing out`)
})

// bootstrapOutsider makes a token for a user of another organization. It puts
// the suite's own token file back afterwards: env-bootstrap rewrites it.
function bootstrapOutsider(): string {
	const tokenFile = join(cacheDir, 'platform-token')
	const emailFile = join(cacheDir, 'platform-email')
	const savedToken = readFileSync(tokenFile, 'utf8')
	const savedEmail = readFileSync(emailFile, 'utf8')
	try {
		const result = spawnSync('make', ['--no-print-directory', 'env-bootstrap'], {
			cwd: repoRoot,
			encoding: 'utf8',
			env: {
				...process.env,
				EMAIL: `studio-outsider-${Date.now()}@sibilla.localhost`,
				ORG_SLUG: 'studio-outsider',
				ORG_NAME: 'Studio Outsider',
			},
		})
		if (result.status !== 0) {
			throw new Error(`make env-bootstrap exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		const outsider = readFileSync(tokenFile, 'utf8').trim()
		if (outsider === '' || outsider === savedToken) throw new Error('env-bootstrap wrote no new token')
		return outsider
	} finally {
		writeFileSync(tokenFile, savedToken)
		writeFileSync(emailFile, savedEmail)
	}
}

// The suite's own token still works after the outsider bootstrap: the second
// bootstrap issues a token, it does not revoke the first.
test('the suite’s own token still works after the outsider bootstrap', async () => {
	const response = await fetch(`${apiUrl}/v1/organizations`, {
		headers: { Authorization: `Bearer ${platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(response.status, 200, `GET /v1/organizations answered ${response.status}`)
})
