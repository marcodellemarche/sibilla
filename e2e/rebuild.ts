// A whole server rebuilt from the bucket and the private key (decision 0028):
// what a project had on the first server is back on the second, on the same
// ref with the same keys. `make rebuild-test` drives it, step by step.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import type { SupabaseClient } from '@supabase/supabase-js'
import {
	api,
	bucket,
	createProject,
	createUser,
	deploySite,
	linkedProject,
	note,
	pushMigration,
	repoRoot,
	secretName,
	secretValue,
	signedInWithPassword,
	target,
	waitForHealthy,
	writeFunction,
	type Keys,
} from './src/upgrade.ts'
import { cli, officialCLIPath } from './src/cli.ts'

const work = join(repoRoot, '.cache', 'rebuild-test')
const keptFile = join(work, 'kept.json')

type Kept = {
	keys: Keys
	email: string
	password: string
	note: string
	filePath: string
	fileBody: string
	siteMarker: string
	domain: string
	siteURL: string
	// When the last thing was written: the backups have to reach past it.
	writtenAt: string
	// When the file was stored. The sidecar writes a manifest only when the
	// files change, so a manifest is never newer than the last file.
	fileWrittenAt: string
}

function kept(): Kept {
	return JSON.parse(readFileSync(keptFile, 'utf8')) as Kept
}

function kubectl(args: string[]): string {
	const result = spawnSync('kubectl', args, { encoding: 'utf8', env: { ...process.env, KUBECONFIG: target.kubeconfigPath() } })
	if (result.status !== 0) throw new Error(`kubectl ${args.join(' ')} exited ${result.status}: ${result.stderr ?? ''}`)
	return result.stdout.trim()
}

function sleep(ms: number): Promise<void> {
	return new Promise((resolve) => setTimeout(resolve, ms))
}

// --- on the first server ----------------------------------------------------------

async function before(): Promise<void> {
	const keys = await createProject(`rebuild-${Date.now()}`)
	const { workdir, options } = linkedProject(keys, 'rebuild')
	pushMigration(workdir)

	const email = `rebuild-${Date.now()}@example.com`
	const password = `pw-${Date.now()}-a-long-one`
	const userId = await createUser(keys, email, password)
	const signedIn = await signedInWithPassword(keys, email, password)
	const body = `a note from the first server ${Date.now()}`
	const inserted = await signedIn.from('notes').insert({ body })
	assert.equal(inserted.error, null, `inserting the note failed: ${inserted.error?.message}`)

	const filePath = `${userId}/rebuild-${Date.now()}.txt`
	const fileBody = `the bytes of a file from the first server ${Date.now()}`
	await uploadUntil(signedIn, filePath, fileBody, 180)
	const fileWrittenAt = new Date().toISOString()

	writeFunction(workdir)
	const deployed = cli(['functions', 'deploy', 'upgradeanswer', '--yes'], {
		...options,
		env: { ...process.env, SIBILLA_SUPABASE_CLI: officialCLIPath() },
	})
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)
	const set = cli(['secrets', 'set', `${secretName}=${secretValue}`, '--yes'], options)
	assert.equal(set.status, 0, `secrets set exited ${set.status}:\n${set.output}`)

	const siteMarker = `site from the first server ${Date.now()}`
	await deploySite(keys, siteMarker)

	const siteURL = 'https://rebuild.example.com'
	const auth = await api(`/v1/projects/${keys.projectRef}/config/auth`, {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ site_url: siteURL, uri_allow_list: `${siteURL}/**` }),
	})
	assert.equal(auth.status, 200, `PATCH config/auth answered ${auth.status}: ${JSON.stringify(auth.body)}`)

	// The box brings its own certificate, so it has no issuer and the route
	// refuses a domain: the row goes in by hand, which is all a rebuild keeps.
	const domain = `rebuild-${Date.now()}.example.com`
	const db = kubectl(['get', 'pod', '-n', 'sibilla-system', '-l', 'app=sibilla-db', '-o', 'jsonpath={.items[0].metadata.name}'])
	kubectl(['exec', '-n', 'sibilla-system', db, '--', 'psql', '-U', 'sibilla', '-d', 'sibilla', '-v', 'ON_ERROR_STOP=1', '-c',
		`insert into site_domains (host, project_ref) values ('${domain}', '${keys.projectRef}')`])

	mkdirSync(work, { recursive: true })
	const value: Kept = {
		keys, email, password, note: body, filePath, fileBody, siteMarker, domain, siteURL, writtenAt: new Date().toISOString(),
		fileWrittenAt,
	}
	writeFileSync(keptFile, JSON.stringify(value, null, 2), { mode: 0o600 })
	note(`${keys.projectRef} has a migration, a row, a user, a file, a function with a secret, a site, sign-in addresses and a domain`)
}

// backedUp waits for the backups to hold everything written: a WAL segment
// pushed well after the last write, nothing spooled, and a manifest of the
// Storage files taken after the file.
async function backedUp(): Promise<void> {
	const { keys, writtenAt, fileWrittenAt } = kept()
	// archive_timeout closes a segment within a minute of a write.
	const past = Date.parse(writtenAt) + 90 * 1000
	const deadline = Date.now() + 15 * 60 * 1000
	let last = ''
	while (Date.now() < deadline) {
		const answer = await api(`/platform/projects/${keys.projectRef}/backups`)
		const body = answer.body as {
			status?: { state: string; wal: { last_pushed_at: string | null; spooled: number } }
			files?: { status?: { manifest_at: string | null; files: number } }
		}
		last = JSON.stringify(body)
		const pushed = Date.parse(body.status?.wal.last_pushed_at ?? '')
		const manifest = Date.parse(body.files?.status?.manifest_at ?? '')
		if (answer.status === 200 && body.status?.state === 'ok' && body.status.wal.spooled === 0 && pushed > past &&
			manifest > Date.parse(fileWrittenAt) && (body.files?.status?.files ?? 0) >= 1) {
			note(`backed up: a segment pushed at ${body.status.wal.last_pushed_at}, files as of ${body.files?.status?.manifest_at}`)
			return
		}
		await sleep(10000)
	}
	throw new Error(`the backups did not reach the last write in 15 minutes: ${last}`)
}

// --- on the second server ---------------------------------------------------------

// awaiting checks the platform's database came back with the project, whose
// stack is not there yet: it waits for a restore and nothing installs it.
async function awaiting(): Promise<void> {
	const { keys } = kept()
	const deadline = Date.now() + 5 * 60 * 1000
	let status = ''
	while (Date.now() < deadline) {
		const shown = await api(`/v1/projects/${keys.projectRef}`).catch((error: unknown) => ({ status: 0, body: String(error) }))
		status = (shown.body as { status?: string } | null)?.status ?? `answered ${shown.status}`
		if (status === 'RESTORING') break
		await sleep(5000)
	}
	assert.equal(status, 'RESTORING', `the project is ${status}, want RESTORING`)
	const namespaces = kubectl(['get', 'namespaces', '-l', 'sibilla.dev/project=true', '-o', 'jsonpath={.items[*].metadata.name}'])
	assert.ok(!namespaces.split(/\s+/).includes(keys.projectRef), `${keys.projectRef} has a namespace before its restore`)
	note(`${keys.projectRef} waits for its restore, with no namespace`)
}

async function after(): Promise<void> {
	const value = kept()
	const { keys } = value
	await waitForHealthy(keys.projectRef, 10 * 60 * 1000)

	const current = await api(`/v1/projects/${keys.projectRef}/api-keys?reveal=true`)
	assert.equal(current.status, 200, `GET api-keys answered ${current.status}`)
	const byType = new Map((current.body as { type: string; api_key: string }[]).map((key) => [key.type, key.api_key]))
	assert.equal(byType.get('publishable'), keys.publishableKey, 'the publishable key changed')
	assert.equal(byType.get('secret'), keys.secretKey, 'the secret key changed')
	note('the same ref answers with the same keys')

	const signedIn = await signedInWithPassword(keys, value.email, value.password)
	const rows = await signedIn.from('notes').select('body')
	assert.equal(rows.error, null, `reading the notes failed: ${rows.error?.message}`)
	assert.ok((rows.data ?? []).some((row) => row.body === value.note), `the note is not there: ${JSON.stringify(rows.data)}`)
	note(`${value.email} signs in with the same password and reads the row`)

	const downloaded = await signedIn.storage.from(bucket).download(value.filePath)
	assert.equal(downloaded.error, null, `downloading ${value.filePath} failed: ${downloaded.error?.message}`)
	assert.equal(await downloaded.data?.text(), value.fileBody, 'the file came back changed')
	note('the file has the same bytes')

	const answer = await invokeUntil(keys, value, 180)
	assert.equal(answer.secret, secretValue, `the function answered ${JSON.stringify(answer)}`)
	note('the function answers with its secret, its code from the platform and its secret from the backup')

	const site = await fetch(`${target.siteOrigin(keys.projectRef)}/`, { signal: AbortSignal.timeout(30000) })
	const siteBody = await site.text()
	assert.equal(site.status, 200, `the site answered ${site.status}`)
	assert.ok(siteBody.includes(value.siteMarker), `the site serves ${siteBody.slice(0, 120)}`)
	note('the site serves the deploy from the first server')

	const domains = await api(`/platform/projects/${keys.projectRef}/site/domains`)
	const hosts = ((domains.body as { domains?: { host: string }[] } | null)?.domains ?? []).map((domain) => domain.host)
	assert.ok(hosts.includes(value.domain), `the domains are ${JSON.stringify(domains.body)}`)
	note(`the domain ${value.domain} is still the site's`)

	const auth = await api(`/v1/projects/${keys.projectRef}/config/auth`)
	assert.equal((auth.body as { site_url?: string }).site_url, value.siteURL, `config/auth is ${JSON.stringify(auth.body)}`)
	const rendered = kubectl(['get', 'deployments', '-n', keys.projectRef, '-o', 'json'])
	assert.ok(rendered.includes(value.siteURL), `no Deployment of ${keys.projectRef} carries ${value.siteURL}`)
	note('the sign-in addresses are the ones set on the first server, and the stack runs with them')

	// The restored backend backs up to an archive of its own.
	const deadline = Date.now() + 15 * 60 * 1000
	let last = ''
	while (Date.now() < deadline) {
		const backups = await api(`/platform/projects/${keys.projectRef}/backups`)
		last = JSON.stringify(backups.body)
		if ((backups.body as { status?: { state?: string } } | null)?.status?.state === 'ok') break
		await sleep(10000)
	}
	assert.match(last, /"state":"ok"/, `the restored backend's backups: ${last}`)
	note('the restored backend is backed up')

	const fresh = await createProject(`rebuild-after-${Date.now()}`)
	note(`a new project can be created on the second server: ${fresh.projectRef}`)
}

// --- helpers ----------------------------------------------------------------------

async function uploadUntil(signedIn: SupabaseClient, path: string, body: string, timeoutSeconds: number): Promise<void> {
	const deadline = Date.now() + timeoutSeconds * 1000
	let last = ''
	while (Date.now() < deadline) {
		const uploaded = await signedIn.storage.from(bucket).upload(path, body, { contentType: 'text/plain' })
		if (uploaded.error === null) return
		last = uploaded.error.message
		await sleep(3000)
	}
	throw new Error(`uploading ${path} failed for ${timeoutSeconds}s: ${last}`)
}

async function invokeUntil(keys: Keys, value: Kept, timeoutSeconds: number): Promise<{ secret?: string }> {
	const deadline = Date.now() + timeoutSeconds * 1000
	let last = ''
	while (Date.now() < deadline) {
		const signedIn = await signedInWithPassword(keys, value.email, value.password)
		const invoked = await signedIn.functions.invoke('upgradeanswer', { body: {} })
		let answer: unknown = invoked.data
		if (typeof answer === 'string') {
			try {
				answer = JSON.parse(answer)
			} catch {
				answer = null
			}
		}
		const fields = (typeof answer === 'object' && answer !== null ? answer : {}) as { secret?: string }
		if (fields.secret === secretValue) return fields
		last = `${invoked.error?.message ?? 'no error'} ${JSON.stringify(invoked.data)}`
		await sleep(3000)
	}
	throw new Error(`the function did not answer with its secret in ${timeoutSeconds}s: ${last}`)
}

// ref prints the project's ref, for the script's restore command.
function ref(): void {
	console.log(kept().keys.projectRef)
}

const steps: Record<string, () => Promise<void> | void> = { before, backedUp, awaiting, after, ref }

// Node reads NODE_EXTRA_CA_CERTS only when it starts, and the box's hosts are
// signed by the throwaway CA, as in upgrade.ts.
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
		console.error(`usage: node rebuild.ts ${Object.keys(steps).join('|')}`)
		process.exit(2)
	}
	if (step !== 'before' && !existsSync(keptFile)) throw new Error(`${keptFile} is not there: run the "before" step first`)
	await run()
}

if (!rerunTrustingTheCA()) await main()
