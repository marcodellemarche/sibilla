// The upgrade of a server that has been running for a while: what a project had
// before it is still there and works after it, and a request loop says nothing
// was down while it happened. `make upgrade-test` drives it, step by step.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { connect } from 'node:tls'
import { join } from 'node:path'
import type { SupabaseClient } from '@supabase/supabase-js'
import {
	api,
	bucket,
	createProject,
	deploySite,
	linkedProject,
	note,
	podReport,
	pushMigration,
	repoRoot,
	secretName,
	secretValue,
	createUser,
	signedInWithPassword,
	target,
	waitForHealthy,
	writeFunction,
	type Kept,
	type Keys,
} from './src/upgrade.ts'
import { cli, officialCLIPath } from './src/cli.ts'

// The file the upgrade test keeps between its steps, so the one after the
// upgrade asks about what the one before it made.
const keptFile = join(repoRoot, '.cache', 'upgrade-test', 'kept.json')
// Where the request loop writes what it saw, one line per second.
const loopFile = process.env.UPGRADE_REQUESTS_LOG ?? join(repoRoot, '.cache', 'upgrade-test', 'requests.log')

const keysFile = join(repoRoot, '.cache', 'upgrade-test', 'keys.json')

function kept(): Kept {
	return JSON.parse(readFileSync(keptFile, 'utf8')) as Kept
}

function save(value: Kept): void {
	writeFileSync(keptFile, JSON.stringify(value, null, 2), { mode: 0o600 })
}

function saveKeys(keys: Keys): void {
	writeFileSync(keysFile, JSON.stringify(keys, null, 2), { mode: 0o600 })
}

// --- the requests the loop makes --------------------------------------------------

// checkOnce asks the project's site and its REST API and answers what failed, or
// an empty string when both answered.
async function checkOnce(keys: Kept): Promise<string> {
	const site = await fetch(`${target.siteOrigin(keys.keys.projectRef)}/`, {
		redirect: 'manual',
		signal: AbortSignal.timeout(15000),
	}).catch((error: unknown) => error as Error)
	if (site instanceof Error) return `the site: ${site.message}`
	const siteBody = await site.text().catch(() => '')
	if (site.status !== 200 || !siteBody.includes(keys.siteMarker)) {
		return `the site answered ${site.status}: ${siteBody.slice(0, 120)}`
	}

	const rest = await fetch(`${keys.keys.projectUrl}/rest/v1/notes?select=id&limit=1`, {
		headers: { apikey: keys.keys.publishableKey, Authorization: `Bearer ${keys.keys.publishableKey}` },
		signal: AbortSignal.timeout(15000),
	}).catch((error: unknown) => error as Error)
	if (rest instanceof Error) return `REST: ${rest.message}`
	await rest.text().catch(() => '')
	// 200 is a row or none; a 401 is the project's auth refusing a key it should
	// know, which is the failure an upgrade could cause.
	if (rest.status !== 200) return `REST answered ${rest.status}`
	return ''
}

// --- before the upgrade ------------------------------------------------------------

async function before(): Promise<void> {
	const keys = await createProject(`upgrade-${Date.now()}`)
	saveKeys(keys)

	const { workdir, options } = linkedProject(keys, 'before')
	pushMigration(workdir)

	const email = `upgrade-${Date.now()}@example.com`
	const password = `pw-${Date.now()}-a-long-one`
	const userId = await createUser(keys, email, password)
	note(`user ${email} created`)

	// A row, behind row-level security, as the user: it is what the upgrade has
	// to keep.
	const signedIn = await signedInWithPassword(keys, email, password)
	const inserted = await signedIn.from('notes').insert({ body: `a note from before the upgrade ${Date.now()}` }).select('id,body')
	assert.equal(inserted.error, null, `inserting the note failed: ${inserted.error?.message}`)
	const noteRow = inserted.data?.[0] as { id?: number; body?: string } | undefined
	assert.ok(noteRow?.body !== undefined, 'the insert answered no row')

	// A file in Storage, under the user's own prefix, where the policies allow
	// it. The project reports itself healthy a little before its storage does.
	const filePath = `${userId}/upgrade-${Date.now()}.txt`
	const fileBody = `the bytes of a file from before the upgrade ${Date.now()}`
	await uploadUntil(signedIn, filePath, fileBody, 180)

	// A function that answers with a secret, and the secret itself.
	writeFunction(workdir)
	const deployed = cli(['functions', 'deploy', 'upgradeanswer', '--yes'], {
		...options,
		env: { ...process.env, SIBILLA_SUPABASE_CLI: officialCLIPath() },
	})
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)
	const set = cli(['secrets', 'set', `${secretName}=${secretValue}`, '--yes'], options)
	assert.equal(set.status, 0, `secrets set exited ${set.status}:\n${set.output}`)

	const siteMarker = `site from before the upgrade ${Date.now()}`
	const siteDeploy = await deploySite(keys, siteMarker)
	const second = await createProject(`upgrade-second-${Date.now()}`)

	save({
		keys,
		email,
		password,
		userId,
		note: noteRow.body ?? '',
		filePath,
		fileBody,
		siteMarker,
		siteDeploy,
		secondRef: second.projectRef,
	})
	note('the project has a migration, a row, a user, a file, a function with a secret and a site')
	note(`a second project, ${second.projectRef}, has nothing in it`)
}

// --- after the upgrade -------------------------------------------------------------

// restAnswer asks the project's REST API for the notes, as the user's own token.
async function restAnswer(keys: Kept, token: string): Promise<{ status: number; body: unknown }> {
	const response = await fetch(`${keys.keys.projectUrl}/rest/v1/notes?select=id,body`, {
		headers: { apikey: keys.keys.publishableKey, Authorization: `Bearer ${token}` },
		signal: AbortSignal.timeout(30000),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

async function after(): Promise<void> {
	const keys = kept()

	// The keys are the same ones: the platform's answer is not what an upgrade
	// changes.
	const current = await fetch(`${target.apiUrl}/v1/projects/${keys.keys.projectRef}/api-keys?reveal=true`, {
		headers: { Authorization: `Bearer ${target.platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(current.status, 200, `GET api-keys answered ${current.status}`)
	const byType = new Map(((await current.json()) as { type: string; api_key: string }[]).map((key) => [key.type, key.api_key]))
	assert.equal(byType.get('publishable'), keys.keys.publishableKey, 'the publishable key changed')
	assert.equal(byType.get('secret'), keys.keys.secretKey, 'the secret key changed')
	note('the keys are the same ones')

	// The user signs in with the same password, and reads its own row.
	const signedIn = await signedInWithPassword(keys.keys, keys.email, keys.password)
	const session = await signedIn.auth.getSession()
	const token = session.data.session?.access_token
	assert.ok(token !== undefined, 'the sign-in answered no access token')
	note(`user ${keys.email} signed in with the same password`)

	const rows = await restAnswer(keys, token)
	assert.equal(rows.status, 200, `REST answered ${rows.status}: ${JSON.stringify(rows.body)}`)
	const bodies = ((rows.body as { body?: string }[]) ?? []).map((row) => row.body)
	assert.ok(bodies.includes(keys.note), `the note is not there: ${JSON.stringify(bodies)}`)
	note('the row is there')

	// The file's bytes, whole.
	const downloaded = await signedIn.storage.from(bucket).download(keys.filePath)
	assert.equal(downloaded.error, null, `downloading ${keys.filePath} failed: ${downloaded.error?.message}`)
	assert.equal(await downloaded.data?.text(), keys.fileBody, 'the file came back changed')
	note('the file has the same bytes')

	// The function's answer, with its secret. Its runtime restarted with the
	// upgrade, so the first call or two can land before the pool has it.
	const answer = await invokeUntil('upgradeanswer', 90)
	assert.equal(answer.secret, secretValue, `the function answered secret ${JSON.stringify(answer.secret)}`)
	assert.equal(answer.kept, true, `the function answered ${JSON.stringify(answer)}`)
	note('the function answers with its secret')

	// The site, still the same deploy.
	const site = await fetch(`${target.siteOrigin(keys.keys.projectRef)}/`, { signal: AbortSignal.timeout(30000) })
	const siteBody = await site.text()
	assert.equal(site.status, 200, `the site answered ${site.status}`)
	assert.ok(siteBody.includes(keys.siteMarker), `the site serves ${siteBody.slice(0, 120)}`)
	note('the site serves the deploy from before the upgrade')

	// Every live project's site has an Ingress of its own (decision 0026). The
	// box's certificate is the operator's own, so that Ingress asks for none and
	// the operator's covers the site, as the loop's requests showed throughout.
	const siteHost = `${keys.keys.projectRef}.site.${target.domain}`
	const siteIngress = kubectl(['get', 'ingress', '-n', 'sibilla-system', `sibilla-site-${keys.keys.projectRef}`,
		'-o', 'jsonpath={.spec.rules[0].host}|{.spec.tls}'])
	assert.equal(siteIngress, `${siteHost}|`, `the site's own Ingress is ${JSON.stringify(siteIngress)}`)
	const certificate = await sitePeerCertificate(siteHost)
	assert.ok(certificate.authorized, `${siteHost} presented a certificate that does not verify: ${certificate.error}`)
	note('the site has its own Ingress and a certificate that verifies for its name')

	// The box's certificate is the operator's own, so nothing can issue one for a
	// custom domain: the route is there and says why it refuses.
	const domain = await api(`/platform/projects/${keys.keys.projectRef}/site/domains`, {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ host: 'upgrade.example.com' }),
	})
	assert.equal(domain.status, 409, `adding a domain answered ${domain.status}: ${JSON.stringify(domain.body)}`)
	assert.match(JSON.stringify(domain.body), /no certificate issuer/)
	note('a custom domain is refused, since this install has no certificate issuer')

	// A new project can still be created, which is what the platform being whole
	// means.
	const fresh = await createProject(`upgrade-after-${Date.now()}`)
	assert.equal(fresh.projectRef.length, 20)
	note(`a new project was created after the upgrade: ${fresh.projectRef}`)

	// The platform runs the bundle it was moved to: after a failed upgrade, the
	// one it ran just before it.
	const version = process.env.UPGRADE_EXPECT_VERSION ?? ''
	assert.notEqual(version, '', 'UPGRADE_EXPECT_VERSION is not set')
	for (const name of ['sibilla-api', 'sibilla-console', 'sibilla-sites']) {
		const image = platformImage(name)
		assert.ok(image.endsWith(`:${version}`), `${name} runs ${image}, want the bundle ${version}`)
	}
	note(`the platform runs the bundle ${version}`)

	// The sites server carries the drain pause, which is what a request that
	// lands on a stopping pod needs.
	const pause = kubectl(['get', 'deploy', 'sibilla-sites', '-n', 'sibilla-system',
		'-o', 'jsonpath={.spec.template.spec.containers[0].lifecycle.preStop.sleep.seconds}'])
	assert.equal(pause, '5', `the sites server's drain pause is ${JSON.stringify(pause)}`)
	note('the sites server drains for 5s before it stops')

	// The Postgres pod of the project is the same one: the upgrade moves the
	// platform, not a project's database.
	const uid = postgresUid(keys.keys.projectRef)
	const before = readFileSync(join(repoRoot, '.cache', 'upgrade-test', 'postgres-uid'), 'utf8').trim()
	// Turning backups on restarts Postgres once (decision 0024); any other
	// upgrade leaves it alone.
	if (process.env.UPGRADE_BACKUPS_TURNED_ON === '1') {
		assert.notEqual(uid, before, 'turning backups on did not restart the project\'s Postgres with its archive settings')
		note(`the project's Postgres restarted once, for its backups (uid ${before} to ${uid})`)
		return
	}
	assert.equal(uid, before, `the project's Postgres pod is ${uid}, and was ${before} before the upgrade`)
	note(`the project's Postgres pod is the same one (uid ${uid})`)
}

// backups waits for the project's backups to work: a base backup and its WAL
// on S3, and the keys with them.
async function backups(): Promise<void> {
	const { keys } = kept()
	const deadline = Date.now() + 10 * 60 * 1000
	// A move is done once Helm is, and the operator restarts Postgres after it:
	// the new pod has to be there before anything is asked of the project.
	const before = readFileSync(join(repoRoot, '.cache', 'upgrade-test', 'postgres-uid'), 'utf8').trim()
	while (Date.now() < deadline && postgresUid(keys.projectRef) === before) {
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
	await waitForHealthy(keys.projectRef, Math.max(deadline - Date.now(), 1000))
	// Auth's pool holds connections to the Postgres that went away; how long it
	// takes to answer again is part of what turning backups on costs.
	const restarted = Date.now()
	const { email, password } = kept()
	for (;;) {
		const failure = await signedInWithPassword(keys, email, password).then(
			() => null,
			(error: unknown) => error as Error,
		)
		if (failure === null) break
		if (Date.now() > deadline) throw new Error(`auth did not answer after Postgres restarted: ${failure.message}`)
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
	note(`auth answers ${Math.round((Date.now() - restarted) / 1000)}s after the new Postgres pod appeared`)
	for (;;) {
		const rest = await fetch(`${keys.projectUrl}/rest/v1/notes?select=id&limit=1`, {
			headers: { apikey: keys.publishableKey, Authorization: `Bearer ${keys.publishableKey}` },
			signal: AbortSignal.timeout(15000),
		}).catch((error: unknown) => error as Error)
		if (!(rest instanceof Error) && rest.status === 200) break
		if (Date.now() > deadline) throw new Error('REST did not answer after Postgres restarted')
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	note(`REST answers ${Math.round((Date.now() - restarted) / 1000)}s after the new Postgres pod appeared`)
	let last = ''
	while (Date.now() < deadline) {
		const response = await fetch(`${target.apiUrl}/platform/projects/${keys.projectRef}/backups`, {
			headers: { Authorization: `Bearer ${target.platformToken()}` },
			signal: AbortSignal.timeout(15000),
		}).catch((error: unknown) => error as Error)
		if (!(response instanceof Error) && response.status === 200) {
			const body = (await response.json()) as { status?: { state: string; window_from: string | null; window_to: string | null } }
			last = JSON.stringify(body)
			if (body.status?.state === 'ok') {
				note(`the project is backed up, window ${body.status.window_from} to ${body.status.window_to}`)
				return
			}
		} else {
			last = response instanceof Error ? response.message : `answered ${response.status}`
		}
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
	throw new Error(`the project's backups did not work within 10 minutes: ${last}`)
}

// oneAtATime says the two projects' Postgres pods restarted one after the
// other: the second one started only once the first was ready again, which is
// what an upgrade that changes a project's database pod promises.
function oneAtATime(): void {
	const { keys, secondRef } = kept()
	const pods = [keys.projectRef, secondRef].map((ref) => {
		const [started, ready] = kubectl(['get', 'pod', '-n', ref, `${ref}-supabase-project-postgres-0`, '-o',
			'jsonpath={.metadata.creationTimestamp} {.status.conditions[?(@.type=="Ready")].lastTransitionTime}']).split(' ')
		note(`${ref}: Postgres started at ${started}, ready at ${ready}`)
		return { ref, started: Date.parse(started ?? ''), ready: Date.parse(ready ?? '') }
	}).sort((a, b) => a.started - b.started)
	const [first, next] = pods
	assert.ok(first !== undefined && next !== undefined)
	assert.ok(!Number.isNaN(first.ready) && !Number.isNaN(next.started), 'a Postgres pod has no start or ready time')
	assert.ok(next.started >= first.ready,
		`${next.ref}'s Postgres started before ${first.ref}'s was ready again: both restarted at once`)
	note(`the two Postgres pods restarted one at a time, ${Math.round((next.started - first.ready) / 1000)}s apart`)
}

// kubectl runs one read against the box and answers what it printed.
function kubectl(args: string[]): string {
	const result = spawnSync('kubectl', args, { encoding: 'utf8', env: { ...process.env, KUBECONFIG: target.kubeconfigPath() } })
	if (result.status !== 0) throw new Error(`kubectl ${args.join(' ')} exited ${result.status}: ${result.stderr ?? ''}`)
	return result.stdout.trim()
}

// sitePeerCertificate opens TLS to a host on the target's HTTPS port, trusting
// only the target's CA, and answers whether the name verified.
function sitePeerCertificate(host: string): Promise<{ authorized: boolean; error: string }> {
	return new Promise((resolve, reject) => {
		const socket = connect({
			host: '127.0.0.1',
			port: target.httpsPort,
			servername: host,
			ca: readFileSync(target.caCertPath()),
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

// platformImage is the image the first container of a platform Deployment runs.
function platformImage(name: string): string {
	return kubectl(['get', 'deploy', name, '-n', 'sibilla-system', '-o', 'jsonpath={.spec.template.spec.containers[0].image}'])
}

// uploadUntil uploads a file, trying again while the project's storage is still
// coming up after the project itself said it was healthy.
async function uploadUntil(
	signedIn: SupabaseClient,
	path: string,
	body: string,
	timeoutSeconds: number,
): Promise<void> {
	const deadline = Date.now() + timeoutSeconds * 1000
	let last = ''
	while (Date.now() < deadline) {
		const uploaded = await signedIn.storage.from(bucket).upload(path, body, { contentType: 'text/plain' })
		if (uploaded.error === null) return
		last = `${uploaded.error.message} (${uploaded.error.name})`
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	throw new Error(`uploading ${path} failed for ${timeoutSeconds}s: ${last}`)
}

// invokeUntil calls a function until it answers the shape the test asked for, or
// gives up after the timeout and says what came back.
async function invokeUntil(slug: string, timeoutSeconds: number): Promise<{ secret?: string; kept?: boolean }> {
	const deadline = Date.now() + timeoutSeconds * 1000
	let last = ''
	while (Date.now() < deadline) {
		const signedIn = await signedInWithPassword(kept().keys, kept().email, kept().password)
		const invoked = await signedIn.functions.invoke(slug, { body: {} })
		// supabase-js reads the body as JSON only when the function says it is
		// JSON, so the body itself is what the test looks at.
		let answer = invoked.data
		if (typeof answer === 'string') {
			try {
				answer = JSON.parse(answer)
			} catch {
				answer = null
			}
		}
		const fields = (typeof answer === 'object' && answer !== null ? answer : {}) as {
			secret?: string
			kept?: boolean
		}
		if (fields.secret === secretValue) return fields
		last = `${invoked.error?.message ?? 'no error'} ${JSON.stringify(invoked.data)}`
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	throw new Error(`${slug} did not answer with its secret in ${timeoutSeconds}s: ${last}`)
}

// postgresUid is the uid of the container running a project's Postgres.
function postgresUid(ref: string): string {
	const pods = spawnSync('kubectl', ['get', 'pod', '-n', ref, '-o', 'jsonpath={.items[*].metadata.name}'], {
		encoding: 'utf8',
		env: { ...process.env, KUBECONFIG: target.kubeconfigPath() },
	})
	if (pods.status !== 0) throw new Error(`kubectl get pod exited ${pods.status}: ${pods.stderr ?? ''}`)
	const pod = pods.stdout.split(/\s+/).find((name) => name.includes('postgres'))
	if (pod === undefined) throw new Error(`no Postgres pod in ${ref}: ${pods.stdout}`)
	const uid = spawnSync(
		'kubectl',
		['get', 'pod', '-n', ref, pod, '-o', 'jsonpath={.metadata.uid}'],
		{ encoding: 'utf8', env: { ...process.env, KUBECONFIG: target.kubeconfigPath() } },
	)
	if (uid.status !== 0) throw new Error(`kubectl get pod ${pod} exited ${uid.status}: ${uid.stderr ?? ''}`)
	return uid.stdout.trim()
}

// --- the loop ---------------------------------------------------------------------

// loop asks the site and the REST API every second while the upgrade runs, and
// writes one line per request to the log the driver reads afterwards.
async function loop(seconds: number): Promise<void> {
	const keys = kept()
	const lines: string[] = []
	const deadline = Date.now() + seconds * 1000
	let siteFailures = 0
	let restFailures = 0
	while (Date.now() < deadline) {
		// When the request was made: one that waits ends seconds later, and the
		// test compares this with when the platform database was away.
		const at = new Date().toISOString()
		const failure = await checkOnce(keys)
		if (failure === '') {
			lines.push(`${at} ok`)
		} else if (failure.startsWith('the site')) {
			siteFailures++
			lines.push(`${at} site ${failure}`)
		} else {
			restFailures++
			lines.push(`${at} rest ${failure}`)
		}
		writeFileSync(loopFile, `${lines.join('\n')}\n`)
		await new Promise((resolve) => setTimeout(resolve, 1000))
	}
	console.log(`LOOP site-failures=${siteFailures} rest-failures=${restFailures} requests=${lines.length}`)
}

// uidBefore records the project's Postgres pod uid, which has to be the same one
// after the upgrade.
function uidBefore(): void {
	const ref = (JSON.parse(readFileSync(keysFile, 'utf8')) as Keys).projectRef
	writeFileSync(join(repoRoot, '.cache', 'upgrade-test', 'postgres-uid'), `${postgresUid(ref)}\n`)
}

// waitForPlatform waits until the platform API answers its health check and the
// project it is asked about, which a server coming back from a failed upgrade
// does after its pods are up.
async function waitForPlatform(timeoutMs: number): Promise<void> {
	const deadline = Date.now() + timeoutMs
	let last = ''
	while (Date.now() < deadline) {
		const health = await fetch(`${target.apiUrl}/healthz`, { signal: AbortSignal.timeout(15000) }).catch(
			(error: unknown) => error as Error,
		)
		if (health instanceof Error) {
			last = health.message
		} else if (health.status === 200) {
			return
		} else {
			last = `healthz answered ${health.status}`
		}
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	throw new Error(`the platform did not answer /healthz in ${timeoutMs / 1000}s: ${last}`)
}

const steps: Record<string, () => Promise<void> | void> = {
	before,
	after,
	uidBefore,
	backups,
	oneAtATime,
	loop: () => loop(Number(process.env.UPGRADE_LOOP_SECONDS ?? 600)),
	// The platform answers again, and the project with it: what a failed upgrade
	// has to leave behind is a server that works, not one that is starting.
	healthy: async () => {
		const ref = (JSON.parse(readFileSync(keysFile, 'utf8')) as Keys).projectRef
		await waitForPlatform(Number(process.env.UPGRADE_HEALTHY_SECONDS ?? 600) * 1000)
		await waitForHealthy(ref, Number(process.env.UPGRADE_HEALTHY_SECONDS ?? 600) * 1000)
	},
}

// Node reads NODE_EXTRA_CA_CERTS only when it starts, and the box's hosts are
// signed by the throwaway CA: a run that does not trust it yet starts itself
// again with it, the way run.ts does for the suite.
function rerunTrustingTheCA(): boolean {
	const ca = target.caCertPath()
	if (process.env.NODE_EXTRA_CA_CERTS === ca) return false
	if (!existsSync(ca)) throw new Error(`no CA at ${ca}: is the box installed?`)
	const child = spawnSync(process.execPath, process.argv.slice(1), {
		env: { ...process.env, NODE_EXTRA_CA_CERTS: ca },
		stdio: 'inherit',
	})
	process.exit(child.status ?? 1)
}

async function main(): Promise<void> {
	const step = process.argv[2] ?? ''
	const run = steps[step]
	if (run === undefined) {
		console.error(`usage: node upgrade.ts ${Object.keys(steps).join('|')}`)
		process.exit(2)
	}
	if ((step === 'after' || step === 'loop') && !existsSync(keptFile)) {
		throw new Error(`${keptFile} is not there: run the "before" step first`)
	}
	await run()
}

if (!rerunTrustingTheCA()) await main()
