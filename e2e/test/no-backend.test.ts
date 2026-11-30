// A project created without a backend (decision 0026): a backend added and
// removed through the API, then a second one through sibilla, with the official
// CLI and supabase-js on the first. console-no-backend.test.ts goes on with it.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes, randomUUID } from 'node:crypto'
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import { connect } from 'node:tls'
import test, { after, before } from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { dbEnv, officialCli, privateDirectory, readLinkFile, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot, repoRoot, siteOnlyProjectName } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

const platform = target()
const name = siteOnlyProjectName()
const domain = `site-only-${randomBytes(4).toString('hex')}.localhost`
const marker = `site-only-${randomBytes(4).toString('hex')}`
let ref = ''
// console-no-backend.test.ts carries the project on and deletes it; a run of this
// file without that one deletes it here.
const files = (process.env.SIBILLA_E2E_FILES ?? '').split(',').map((file) => file.trim())
const handedOn = files.join('') === '' || files.includes('console-no-backend')
// What the first backend held, to find it again in its final copy and to tell
// the second backend's keys from its own.
let firstNote = ''
let firstKeys = { publishable: '', secret: '' }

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
	if (ref !== '' && !handedOn) await deleteProject(ref).catch(() => undefined)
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
			return response.status === 200 && (await response.text()).includes(marker) ? true : null
		})
	})
}

type SiteState = { url: string; live: number | null; deploys: { number: number; live: boolean }[] }

async function siteState(): Promise<SiteState> {
	const response = await apiRequest(`/platform/projects/${ref}/site`)
	assert.equal(response.status, 200, `GET site answered ${response.status}`)
	const site = (await response.json()) as SiteState
	return { url: site.url, live: site.live, deploys: site.deploys.map(({ number, live }) => ({ number, live })) }
}

// servedAddresses are the addresses the site answers on: its own host and,
// where the suite can reach it, its custom domain.
function servedAddresses(): string[] {
	const addresses = [`${platform.siteOrigin(ref)}/`]
	if (platform.name === 'local') addresses.push(`https://${domain}:${platform.httpsPort}/`)
	return addresses
}

// missedPages fetches every address once and names the ones that did not
// answer the deploy.
async function missedPages(): Promise<string[]> {
	const missed: string[] = []
	for (const address of servedAddresses()) {
		try {
			const response = await fetch(address, { headers: { Accept: 'text/html' }, signal: AbortSignal.timeout(15000) })
			const body = await response.text()
			if (response.status !== 200 || !body.includes(marker)) missed.push(`${address} answered ${response.status}`)
		} catch (error) {
			missed.push(`${address}: ${String(error)}`)
		}
	}
	return missed
}

async function projectKeys(): Promise<{ publishable: string; secret: string }> {
	const keys = await apiRequest(`/v1/projects/${ref}/api-keys?reveal=true`)
	assert.equal(keys.status, 200, `api-keys answered ${keys.status}`)
	const byType = new Map(((await keys.json()) as { type: string; api_key: string }[]).map((key) => [key.type, key.api_key]))
	const publishable = byType.get('publishable')
	const secret = byType.get('secret')
	assert.ok(publishable !== undefined && secret !== undefined, 'the api-keys answer has no publishable or secret key')
	return { publishable, secret }
}

// stackAnswers says whether the API host reaches the project's own auth, not
// the sites server's 503.
async function stackAnswers(publishable: string): Promise<boolean> {
	const response = await fetch(`${platform.projectUrl(ref)}/auth/v1/health`, {
		headers: { apikey: publishable },
		signal: AbortSignal.timeout(15000),
	})
	await response.text()
	return response.status === 200
}

test('adding a backend brings the stack up while the site and its domain keep serving', async () => {
	const before = await siteState()
	assert.equal(before.deploys.length, 1, `the site has ${before.deploys.length} deploys`)

	const added = await apiRequest(`/platform/projects/${ref}/backend`, platform.platformToken(), { method: 'POST' })
	const body = (await added.json()) as Project
	assert.equal(added.status, 202, `the add answered ${added.status}: ${JSON.stringify(body)}`)
	assert.equal(body.ref, ref)
	assert.equal(body.status, 'COMING_UP')

	const again = await apiRequest(`/platform/projects/${ref}/backend`, platform.platformToken(), { method: 'POST' })
	assert.equal(again.status, 409, `a second add answered ${again.status}`)

	// The site is asked on every round, from the add until the API host
	// answers the stack, so a single miss in between fails the test.
	const missed: string[] = []
	const deadline = Date.now() + 20 * 60 * 1000
	let status = ''
	let publishable = ''
	while (true) {
		missed.push(...(await missedPages()))
		const shown = await apiRequest(`/v1/projects/${ref}`)
		status = ((await shown.json()) as Project).status
		assert.notEqual(status, 'INIT_FAILED', 'the backend failed to come up')
		if (status === 'ACTIVE_HEALTHY') {
			if (publishable === '') publishable = (await projectKeys()).publishable
			if (await stackAnswers(publishable).catch(() => false)) break
		}
		assert.ok(Date.now() < deadline, `the API host does not answer the stack after 20 minutes, the project is ${status}`)
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	missed.push(...(await missedPages()))
	assert.deepEqual(missed, [], 'the site missed while the backend came up')
	assert.deepEqual(await siteState(), before, 'the site changed with the backend')

	if (platform.name === 'local') {
		const apiHost = new URL(platform.projectUrl(ref)).hostname
		const served = await verifiedCertificate(apiHost)
		assert.ok(served.authorized, `${apiHost} presented a certificate that does not verify: ${served.error}`)
		const ingress = kubectl(['get', 'ingress', '-n', 'sibilla-system', `sibilla-site-${ref}`, '-o', 'jsonpath={.spec.rules[*].host}'])
		assert.equal(ingress.status, 0, ingress.output)
		assert.equal(ingress.output, new URL(platform.siteOrigin(ref)).hostname, 'the site Ingress still names the API host')
	}
})

test('the official CLI links, pushes a migration and deploys a function, and supabase-js reads a row', async () => {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-add-backend-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	const options = { token: platform.platformToken(), workdir, env: dbEnv() }

	const linked = officialCli(['link', '--project-ref', ref], options)
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	const pushed = officialCli(['db', 'push', '--remote', '--yes'], options)
	assert.equal(pushed.status, 0, `db push exited ${pushed.status}:\n${pushed.output}`)
	const deployed = officialCli(['functions', 'deploy', 'withshared', '--yes'], options)
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)

	const { publishable, secret } = await projectKeys()
	const greeting = await waitFor('the function does not answer', 120, async () => {
		const response = await fetch(`${platform.projectUrl(ref)}/functions/v1/withshared`, {
			headers: { apikey: publishable },
			signal: AbortSignal.timeout(15000),
		})
		const text = await response.text()
		return response.status === 200 ? text : null
	})
	assert.equal(greeting, 'hello withshared from the shared module')

	const client = createClient(platform.projectUrl(ref), secret, { auth: { persistSession: false } })
	const note = `added backend ${randomBytes(4).toString('hex')}`
	const inserted = await client.from('notes').insert({ owner: randomUUID(), body: note })
	assert.equal(inserted.error, null, `the insert failed: ${inserted.error?.message}`)
	const read = await client.from('notes').select('body').eq('body', note)
	assert.equal(read.error, null, `the read failed: ${read.error?.message}`)
	assert.deepEqual(read.data, [{ body: note }])
	firstNote = note
	firstKeys = { publishable, secret }
})

// backupsEnabled says whether the install keeps a final copy of a removed
// backend, which decides the body of the removal.
async function backupsEnabled(): Promise<boolean> {
	const response = await apiRequest(`/platform/projects/${ref}/backups`)
	assert.equal(response.status, 200, `GET backups answered ${response.status}`)
	return ((await response.json()) as { enabled: boolean }).enabled
}

let removedWithCopy = false
// Every note the first backend acknowledged while it was being removed: each
// one must be in its final copy.
const acknowledged: string[] = []

// writeUntil inserts a note after another through the API host until stopped,
// and keeps the ones the backend acknowledged. It says whether the API host
// answered the sites server's 503 at some point, which is the fence.
async function writeUntil(stopped: () => boolean): Promise<{ fenced: boolean; failures: string[] }> {
	const client = createClient(platform.projectUrl(ref), firstKeys.secret, { auth: { persistSession: false } })
	const failures: string[] = []
	let fenced = false
	for (let i = 0; !stopped(); i++) {
		const body = `${marker} loop ${i}`
		try {
			const inserted = await client.from('notes').insert({ owner: randomUUID(), body }).abortSignal(AbortSignal.timeout(15000))
			if (inserted.error === null && inserted.status === 201) acknowledged.push(body)
			else if (inserted.status === 503 && inserted.error?.message === `project ${ref} has no backend`) fenced = true
			else failures.push(`${inserted.status} ${inserted.error?.message ?? ''}`)
		} catch (error) {
			failures.push(String(error))
		}
		await new Promise((resolve) => setTimeout(resolve, 200))
	}
	return { fenced, failures }
}

test('removing the backend keeps the site serving and leaves a project with no backend', async () => {
	const before = await siteState()
	removedWithCopy = await backupsEnabled()
	const remove = (body: unknown): Promise<Response> =>
		apiRequest(`/platform/projects/${ref}/backend`, platform.platformToken(), {
			method: 'DELETE',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify(body),
		})

	const wrongName = await remove({ name: `${name} typo`, without_copy: !removedWithCopy })
	assert.equal(wrongName.status, 400, `a removal with another name answered ${wrongName.status}`)
	// The app keeps writing through the removal, as a real one would.
	let removalDone = false
	const writes = writeUntil(() => removalDone)
	await new Promise((resolve) => setTimeout(resolve, 3000))
	const removed = await remove({ name, without_copy: !removedWithCopy })
	const body = (await removed.json()) as Project
	assert.equal(removed.status, 202, `the removal answered ${removed.status}: ${JSON.stringify(body)}`)
	assert.equal(body.status, 'PAUSING')

	// The site is asked on every round, from the removal until the project has
	// no backend, so a single miss in between fails the test.
	const missed: string[] = []
	const deadline = Date.now() + 20 * 60 * 1000
	while (true) {
		missed.push(...(await missedPages()))
		const shown = await apiRequest(`/v1/projects/${ref}`)
		const status = ((await shown.json()) as Project).status
		if (status === 'INACTIVE') break
		if (status !== 'PAUSING') removalDone = true
		assert.equal(status, 'PAUSING', `the project went to ${status} during the removal`)
		assert.ok(Date.now() < deadline, 'the backend is still being removed after 20 minutes')
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	removalDone = true
	const { fenced, failures } = await writes
	console.log(`   > ${acknowledged.length} writes acknowledged during the removal, ${failures.length} failed otherwise`)
	assert.ok(acknowledged.length > 0, 'no write was acknowledged before the removal')
	if (removedWithCopy) assert.ok(fenced, 'the API host never answered the 503 during the removal')
	missed.push(...(await missedPages()))
	assert.deepEqual(missed, [], 'the site missed while the backend went away')
	assert.deepEqual(await siteState(), before, 'the site changed with the removal')

	const keys = await apiRequest(`/v1/projects/${ref}/api-keys?reveal=true`)
	assert.equal(keys.status, 409, `api-keys answered ${keys.status} with no backend`)
	const functions = await apiRequest(`/v1/projects/${ref}/functions`)
	assert.equal(functions.status, 409, `functions answered ${functions.status} with no backend`)
	await waitFor('the API host does not answer the 503 again', 180, async () => {
		const response = await fetch(`${platform.projectUrl(ref)}/rest/v1/notes`, { signal: AbortSignal.timeout(15000) })
		return response.status === 503 ? true : null
	})
	if (platform.name === 'local') {
		await waitFor('the namespace is still there', 120, async () => {
			const namespace = kubectl(['get', 'namespace', ref])
			return namespace.status !== 0 && /NotFound/.test(namespace.output) ? true : null
		})
	}
})

// restoreRun runs admin restore in the API's pod with the local private key.
function restoreRun(args: string[]): { status: number | null; output: string } {
	const privateKey = join(repoRoot, '.cache', 'local-env', 'backup', 'private-key.asc')
	const result = spawnSync('kubectl', ['exec', '-i', '-n', 'sibilla-system', 'deploy/sibilla-api', '--', '/sibilla-api', 'admin', 'restore',
		'--key', '-', ...args], {
		encoding: 'utf8',
		input: readFileSync(privateKey, 'utf8'),
		env: { ...process.env, KUBECONFIG: platform.kubeconfigPath() },
	})
	const output = `${result.stdout ?? ''}${result.stderr ?? ''}`
	console.log(`   > admin restore ${args.join(' ')} exited ${result.status}\n${output.replace(/^/gm, '     | ')}`)
	return { status: result.status, output }
}

test('admin restore brings the removed backend’s last commit back into a new project', async (t) => {
	const privateKey = join(repoRoot, '.cache', 'local-env', 'backup', 'private-key.asc')
	if (platform.name !== 'local' || !removedWithCopy || !existsSync(privateKey)) {
		t.skip('the target keeps no final copy the suite can restore')
		return
	}
	const run = restoreRun(['--project', ref, '--to', 'latest'])
	assert.equal(run.status, 0, `the restore failed:\n${run.output}`)
	assert.match(run.output, new RegExp(`from \\S*/projects/${ref}\\n`), 'the restore did not read the first backend’s archive')
	const match = /^\s+ref: ([a-z]{20})$/m.exec(run.output)
	assert.ok(match, `the restore printed no new ref:\n${run.output}`)
	const restored = match[1] ?? ''
	try {
		const rows = kubectl(['exec', '-n', restored, `${restored}-supabase-project-postgres-0`, '-c', 'postgres', '--', 'psql', '-X',
			'-U', 'supabase_admin', '-d', 'postgres', '-tAc', `select count(*) from public.notes where body = '${firstNote}'`])
		assert.equal(rows.status, 0, rows.output)
		assert.equal(rows.output.trim(), '1', `the restored project has ${rows.output.trim()} rows of the first backend’s note`)
		const looped = kubectl(['exec', '-n', restored, `${restored}-supabase-project-postgres-0`, '-c', 'postgres', '--', 'psql', '-X',
			'-U', 'supabase_admin', '-d', 'postgres', '-tAc', `select body from public.notes where body like '${marker} loop %'`])
		assert.equal(looped.status, 0, looped.output)
		const kept = new Set(looped.output.split('\n').map((line) => line.trim()).filter((line) => line !== ''))
		const lost = acknowledged.filter((body) => !kept.has(body))
		assert.deepEqual(lost, [], `${lost.length} of the ${acknowledged.length} acknowledged writes are not in the final copy`)
	} finally {
		await deleteProject(restored)
	}
})

type BackendJson = { project: { name: string; ref: string }; backend: boolean; status: string }

// backendOf is what sibilla backend --json says of the project.
function backendOf(signedIn: { dir: string; token: string }): BackendJson {
	const shown = sibilla(['backend', '--project', ref, '--json'], { signedIn })
	assert.equal(shown.status, 0, `backend --json exited ${shown.status}:\n${shown.output}`)
	return JSON.parse(shown.stdout) as BackendJson
}

async function untilBackendIs(signedIn: { dir: string; token: string }, wanted: string, minutes: number): Promise<void> {
	await waitFor(`the project is not ${wanted}`, minutes * 60, async () => {
		const { status } = backendOf(signedIn)
		assert.notEqual(status, 'failed', `the project failed on its way to ${wanted}`)
		return status === wanted ? true : null
	})
}

test('a second backend through sibilla alone has new keys and an archive of its own, and goes again', async () => {
	const signedIn = signedInFor(platform.platformToken())
	const workdir = privateDirectory('sibilla-e2e-site-only-')
	const linked = sibilla(['link', name], { signedIn, workdir })
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	assert.match(linked.stdout, /is linked; it has no backend, so only sibilla deploy, rollback and domains work here/)
	assert.equal(readLinkFile(workdir, 'project-ref'), ref)
	assert.equal(backendOf(signedIn).backend, false)

	const added = sibilla(['backend', 'add', '--json'], { signedIn, workdir })
	assert.equal(added.status, 0, `backend add exited ${added.status}:\n${added.output}`)
	assert.equal((JSON.parse(added.stdout) as BackendJson).status, 'coming up')
	await untilBackendIs(signedIn, 'healthy', 20)
	const keys = await waitFor('the second backend does not answer', 5 * 60, async () => {
		const current = await projectKeys()
		return (await stackAnswers(current.publishable)) ? current : null
	})
	assert.deepEqual(await missedPages(), [], 'the site missed with the second backend')
	assert.notEqual(keys.publishable, firstKeys.publishable, 'the second backend has the first one’s publishable key')
	assert.notEqual(keys.secret, firstKeys.secret, 'the second backend has the first one’s secret key')

	const client = createClient(platform.projectUrl(ref), keys.secret, { auth: { persistSession: false } })
	const old = await client.from('notes').select('body').eq('body', firstNote)
	assert.ok(old.error !== null || old.data?.length === 0, 'the second backend holds the first one’s rows')

	if (platform.name === 'local' && removedWithCopy) {
		const archive = await waitFor('the sidecar does not name its archive', 180, async () => {
			const logs = kubectl(['logs', '-n', ref, `${ref}-supabase-project-postgres-0`, '-c', 'backup'])
			return logs.status === 0 && /backing up \S+ to \S+/.test(logs.output) ? logs.output : null
		})
		assert.match(archive, new RegExp(`backing up ${ref} to \\S*/projects/${ref}-2\\n`), 'the second backend writes another archive')
	}

	// With a backend, link is the official CLI's again.
	const backendWorkdir = privateDirectory('sibilla-e2e-site-only-backend-')
	cpSync(join(e2eRoot, 'supabase'), join(backendWorkdir, 'supabase'), { recursive: true, filter: (source) => basename(source) !== '.temp' })
	const relinked = sibilla(['link', name, '--workdir', backendWorkdir], { signedIn, workdir: backendWorkdir, env: dbEnv() })
	assert.equal(relinked.status, 0, `link with a backend exited ${relinked.status}:\n${relinked.output}`)
	assert.doesNotMatch(relinked.output, /it has no backend/)

	const enabled = await backupsEnabled()
	const removed = sibilla(['backend', 'remove', '--confirm', name, '--json', ...(enabled ? [] : ['--without-copy'])], { signedIn, workdir })
	assert.equal(removed.status, 0, `backend remove exited ${removed.status}:\n${removed.output}`)
	const removal = JSON.parse(removed.stdout) as BackendJson & { final_copy: boolean }
	assert.equal(removal.status, 'removing backend')
	assert.equal(removal.final_copy, enabled)
	await untilBackendIs(signedIn, 'site only', 15)
	await waitFor('the site does not serve after the second removal', 60, async () => ((await missedPages()).length === 0 ? true : null))
})
