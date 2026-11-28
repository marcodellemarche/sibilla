// A project created without a backend (decision 0026), from its create to its
// delete, through the API, the official CLI and supabase-js.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { connect } from 'node:tls'
import test, { after, before } from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { officialCli, privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

const platform = target()
const name = `site only ${randomBytes(3).toString('hex')}`
const domain = `site-only-${randomBytes(4).toString('hex')}.localhost`
let ref = ''
let deleted = false

type Project = { ref: string; name: string; status: string }

before(async () => {
	const orgs = await apiRequest('/v1/organizations')
	const org = ((await orgs.json()) as { id: string }[])[0]?.id
	assert.ok(org !== undefined, 'the token has no organization')
	const created = await apiRequest('/v1/projects', platform.platformToken(), {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ name, organization_slug: org, backend: false }),
	})
	const body = (await created.json()) as Project
	assert.equal(created.status, 201, `the create answered ${created.status}: ${JSON.stringify(body)}`)
	assert.equal(body.status, 'INACTIVE')
	ref = body.ref
	console.log(`   > project without a backend, ref ${ref}`)
})

after(async () => {
	if (ref !== '' && !deleted) await deleteProject(ref).catch(() => undefined)
})

function kubectl(args: string[]): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		env: { ...process.env, KUBECONFIG: platform.kubeconfigPath() },
	})
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

async function waitFor<T>(what: string, seconds: number, probe: () => Promise<T | null>): Promise<T> {
	const deadline = Date.now() + seconds * 1000
	let last: unknown = null
	while (Date.now() < deadline) {
		try {
			const value = await probe()
			if (value !== null) return value
		} catch (error) {
			last = error
		}
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	throw new Error(`${what} after ${seconds} s${last === null ? '' : `: ${String(last)}`}`)
}

// verifiedCertificate opens TLS to a host on the platform's port, trusting only
// the target's CA, and answers whether the certificate verified for that name.
function verifiedCertificate(host: string): Promise<{ authorized: boolean; error: string }> {
	return new Promise((resolve, reject) => {
		const socket = connect({
			host: '127.0.0.1',
			port: platform.httpsPort,
			servername: host,
			ca: readFileSync(platform.caCertPath()),
			rejectUnauthorized: false,
		})
		socket.setTimeout(15000, () => socket.destroy(new Error(`TLS to ${host} timed out`)))
		socket.once('secureConnect', () => {
			resolve({ authorized: socket.authorized, error: String(socket.authorizationError ?? '') })
			socket.end()
		})
		socket.once('error', reject)
	})
}

test('the project is listed as INACTIVE, counts no backend and has nothing in the cluster', async () => {
	const shown = await apiRequest(`/v1/projects/${ref}`)
	assert.equal(shown.status, 200)
	assert.equal(((await shown.json()) as Project).status, 'INACTIVE')

	const keys = await apiRequest(`/v1/projects/${ref}/api-keys?reveal=true`)
	const refusal = (await keys.json()) as { message: string }
	assert.equal(keys.status, 409, `api-keys answered ${keys.status}`)
	assert.equal(refusal.message, `project ${name} (${ref}) has no backend: add one from the console or with sibilla backend add`)

	if (platform.name === 'local') {
		const namespace = kubectl(['get', 'namespace', ref])
		assert.notEqual(namespace.status, 0, `the project has a namespace:\n${namespace.output}`)
		assert.match(namespace.output, /NotFound/)
	}
})

test('a deploy is served on the site host with a valid certificate', async () => {
	const marker = `site-only-${randomBytes(4).toString('hex')}`
	const folder = privateDirectory('sibilla-e2e-no-backend-')
	writeFileSync(join(folder, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	const deployed = sibilla(['deploy', folder, '--project', ref], { signedIn: signedInFor(platform.platformToken()) })
	assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)

	// fetch verifies the certificate against the target's CA, so a page here is
	// a valid certificate for the site host.
	const page = await waitFor('the site does not serve the deploy', 120, async () => {
		const response = await fetch(`${platform.siteOrigin(ref)}/`, { headers: { Accept: 'text/html' }, signal: AbortSignal.timeout(15000) })
		const body = await response.text()
		return response.status === 200 && body.includes(marker) ? body : null
	})
	assert.match(page, new RegExp(marker))
})

test('the API host answers 503 with a JSON message, CORS and a valid certificate', async () => {
	const apiHost = new URL(platform.projectUrl(ref)).hostname
	const answer = await waitFor('the API host does not answer the 503', 120, async () => {
		const response = await fetch(`${platform.projectUrl(ref)}/rest/v1/todos`, {
			method: 'POST',
			headers: { Origin: 'https://app.example.com', 'Content-Type': 'application/json' },
			body: '{}',
			signal: AbortSignal.timeout(15000),
		})
		return response.status === 503 ? response : null
	})
	assert.equal(answer.headers.get('access-control-allow-origin'), '*')
	assert.match(answer.headers.get('content-type') ?? '', /application\/json/)
	assert.deepEqual(await answer.json(), { code: 'no_backend', message: `project ${ref} has no backend` })

	const preflight = await fetch(`${platform.projectUrl(ref)}/auth/v1/otp`, {
		method: 'OPTIONS',
		headers: {
			Origin: 'https://app.example.com',
			'Access-Control-Request-Method': 'POST',
			'Access-Control-Request-Headers': 'apikey, content-type',
		},
		signal: AbortSignal.timeout(15000),
	})
	assert.equal(preflight.status, 204)
	assert.equal(preflight.headers.get('access-control-allow-headers'), 'apikey, content-type')

	if (platform.name === 'local') {
		const served = await verifiedCertificate(apiHost)
		assert.ok(served.authorized, `${apiHost} presented a certificate that does not verify: ${served.error}`)
		const ingress = kubectl(['get', 'ingress', '-n', 'sibilla-system', `sibilla-site-${ref}`, '-o', 'jsonpath={.spec.tls[0].hosts}'])
		assert.equal(ingress.status, 0, ingress.output)
		assert.ok(ingress.output.includes(apiHost), `the site's certificate names ${ingress.output}, not ${apiHost}`)
	}
})

test('supabase-js gets the 503’s message from REST and from auth', async () => {
	const client = createClient(platform.projectUrl(ref), 'sb_publishable_none', { auth: { persistSession: false } })
	const rest = await client.from('todos').insert({ title: 'one' })
	assert.equal(rest.status, 503)
	assert.equal(rest.error?.message, `project ${ref} has no backend`)

	const auth = await client.auth.signInWithOtp({ email: 'someone@example.com' })
	assert.ok(auth.error !== null, 'auth did not fail')
	assert.equal(auth.error.message, `project ${ref} has no backend`)
	assert.equal(auth.error.status, 503)
})

test('the official CLI’s link stops with its paused message', () => {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-no-backend-link-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	const linked = officialCli(['link', '--project-ref', ref], { token: platform.platformToken(), workdir })
	assert.notEqual(linked.status, 0, `link succeeded:\n${linked.output}`)
	assert.match(linked.output, /project is paused/, linked.output)
})

if (platform.name === 'local') {
	test('a custom domain gets its certificate and serves the site', async () => {
		const added = await apiRequest(`/platform/projects/${ref}/site/domains`, platform.platformToken(), {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ host: domain }),
		})
		assert.equal(added.status, 201, `the add answered ${added.status}: ${await added.text()}`)
		await waitFor(`${domain} does not serve the site`, 180, async () => {
			const response = await fetch(`https://${domain}:${platform.httpsPort}/`, { headers: { Accept: 'text/html' }, signal: AbortSignal.timeout(15000) })
			return response.status === 200 && (await response.text()).includes('site-only-') ? true : null
		})
	})
}

test('the delete removes the project, its site and its Ingress', async () => {
	await deleteProject(ref)
	deleted = true
	const gone = await fetch(`${platform.siteOrigin(ref)}/`, { signal: AbortSignal.timeout(15000) }).catch(() => null)
	assert.ok(gone === null || gone.status === 404, `the site answered ${gone?.status} after the delete`)
	if (platform.name === 'local') {
		await waitFor('the site Ingress is still there', 60, async () => {
			const ingress = kubectl(['get', 'ingress', '-n', 'sibilla-system', `sibilla-site-${ref}`])
			return ingress.status !== 0 && /NotFound/.test(ingress.output) ? true : null
		})
		const domains = kubectl(['get', 'ingress', '-n', 'sibilla-system', '-l', 'sibilla.dev/custom-domain=true', '-o', 'jsonpath={.items[*].spec.rules[0].host}'])
		assert.ok(!domains.output.includes(domain), `the domain's Ingress is still there: ${domains.output}`)
	}
})
