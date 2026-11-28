// What the upgrade test leaves in a project before the upgrade and asks for
// again after it: a migration's rows, a user, a file in Storage, a function with
// a secret, and a site.

import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createClient, type SupabaseClient } from '@supabase/supabase-js'
import { e2eRoot, repoRoot } from './env.ts'
import { cli, officialCLIPath, sibillaPath } from './cli.ts'
import { VmTarget } from './target.ts'

export const bucket = 'notes-files'
export const secretName = 'SEEN_BY_FUNCTION'
export const secretValue = 'upgrade-secret-value'

export type Keys = { projectRef: string; projectName: string; publishableKey: string; secretKey: string; projectUrl: string }

export type Kept = {
	keys: Keys
	email: string
	password: string
	userId: string
	note: string
	filePath: string
	fileBody: string
	siteMarker: string
	siteDeploy: number
	// A second project with nothing in it, so an upgrade has two Postgres pods
	// to restart and the test can see them go one at a time.
	secondRef: string
}

const target = new VmTarget()

export function note(message: string): void {
	console.log(`   > ${message}`)
}

// api calls the platform API of the server under test with the suite's token.
export async function api(path: string, init: RequestInit = {}): Promise<{ status: number; body: unknown }> {
	const response = await fetch(`${target.apiUrl}${path}`, {
		...init,
		headers: { Authorization: `Bearer ${target.platformToken()}`, ...(init.headers ?? {}) },
		signal: AbortSignal.timeout(60000),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

export async function createProject(name: string): Promise<Keys> {
	const organizations = await api('/v1/organizations')
	if (organizations.status !== 200) throw new Error(`GET /v1/organizations answered ${organizations.status}`)
	const org = (organizations.body as { id?: string }[])[0]?.id
	if (org === undefined) throw new Error('the token has no organization')

	const created = await api('/v1/projects', {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ name, organization_slug: org }),
	})
	if (created.status !== 201) throw new Error(`POST /v1/projects answered ${created.status}: ${JSON.stringify(created.body)}`)
	const ref = (created.body as { ref?: string }).ref
	if (ref === undefined || ref.length !== 20) throw new Error(`the platform returned ref ${JSON.stringify(ref)}`)
	note(`project created, ref ${ref}`)

	const deadline = Date.now() + 20 * 60 * 1000
	let status = ''
	let reported = Date.now()
	while (status !== 'ACTIVE_HEALTHY') {
		if (Date.now() > deadline) {
			throw new Error(`project ${ref} was ${status || 'not reported'} after 20 minutes${podReport(ref)}`)
		}
		await new Promise((resolve) => setTimeout(resolve, 5000))
		const shown = await api(`/v1/projects/${ref}`)
		if (shown.status !== 200) throw new Error(`GET /v1/projects/${ref} answered ${shown.status}`)
		status = (shown.body as { status?: string }).status ?? ''
		if (status === 'INIT_FAILED') throw new Error(`project ${ref} failed to install${podReport(ref)}`)
		// A project coming up pulls its images: half a minute of silence is long
		// enough that a slow box looks like a stuck one.
		if (Date.now() - reported > 30000) {
			reported = Date.now()
			note(`${ref} is ${status}`)
		}
	}
	note(`project ${status}`)

	const keys = await api(`/v1/projects/${ref}/api-keys?reveal=true`)
	if (keys.status !== 200) throw new Error(`GET api-keys answered ${keys.status}`)
	const byType = new Map((keys.body as { type: string; api_key: string }[]).map((key) => [key.type, key.api_key]))
	const publishableKey = byType.get('publishable')
	const secretKey = byType.get('secret')
	if (publishableKey === undefined || secretKey === undefined) throw new Error('the keys answer has no publishable or secret key')

	return { projectRef: ref, projectName: name, publishableKey, secretKey, projectUrl: target.projectUrl(ref) }
}

// waitForHealthy waits until the platform reports the project healthy again,
// which is what a move back and forth has to end in.
export async function waitForHealthy(ref: string, timeoutMs: number): Promise<void> {
	const deadline = Date.now() + timeoutMs
	let status = ''
	while (Date.now() < deadline) {
		const shown = await api(`/v1/projects/${ref}`)
		if (shown.status !== 200) throw new Error(`GET /v1/projects/${ref} answered ${shown.status}`)
		status = (shown.body as { status?: string }).status ?? ''
		if (status === 'ACTIVE_HEALTHY') return
		if (status === 'INIT_FAILED') throw new Error(`project ${ref} failed`)
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
	throw new Error(`project ${ref} was ${status} after ${timeoutMs / 1000}s`)
}

// signedIn is a client signed in with an address and a password, the way a
// person's own app would: the same password after the upgrade proves the
// project's auth kept its users.
export function client(keys: Keys): SupabaseClient {
	return createClient(keys.projectUrl, keys.publishableKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
}

// linkedProject is a throwaway copy of e2e/supabase linked to the project, which
// is what the CLI needs to push, deploy functions and set secrets.
export function linkedProject(keys: Keys, prefix: string): { workdir: string; options: { workdir: string; token: string } } {
	const workdir = mkdtempSync(join(tmpdir(), `sibilla-upgrade-${prefix}-`))
	spawnSync('cp', ['-a', join(e2eRoot, 'supabase'), workdir])
	const token = target.platformToken()
	const linked = cli(['link', '--project-ref', keys.projectRef], {
		token,
		workdir,
		env: { ...process.env, SIBILLA_SUPABASE_CLI: officialCLIPath() },
	})
	if (linked.status !== 0) throw new Error(`link exited ${linked.status}:\n${linked.output}`)
	return { workdir, options: { workdir, token } }
}

// pushMigration pushes the schema of the copy of e2e/supabase, which makes the
// notes table, the bucket and its policies.
export function pushMigration(workdir: string): void {
	const pushed = cli(['db', 'push', '--remote', '--yes'], {
		workdir,
		token: target.platformToken(),
		env: { ...process.env, SIBILLA_SUPABASE_CLI: officialCLIPath() },
	})
	if (pushed.status !== 0) throw new Error(`db push exited ${pushed.status}:\n${pushed.output}`)
}

// tarGz packs a folder of files the way a person's build does.
export function tarGz(files: { path: string; body: string }[]): Buffer {
	const directory = mkdtempSync(join(tmpdir(), 'sibilla-upgrade-site-'))
	try {
		for (const file of files) {
			const full = join(directory, file.path)
			mkdirSync(join(full, '..'), { recursive: true })
			writeFileSync(full, file.body)
		}
		const archive = join(tmpdir(), `sibilla-upgrade-site-${Date.now()}-${Math.random()}.tar.gz`)
		const packed = spawnSync('tar', ['-czf', archive, '-C', directory, '.'], { encoding: 'utf8' })
		if (packed.status !== 0) throw new Error(`tar exited ${packed.status}: ${packed.stderr ?? ''}`)
		const body = readFileSync(archive)
		rmSync(archive, { force: true })
		return body
	} finally {
		rmSync(directory, { recursive: true, force: true })
	}
}

export async function deploySite(keys: Keys, marker: string): Promise<number> {
	const response = await fetch(`${target.apiUrl}/platform/projects/${keys.projectRef}/site/deploys`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${target.platformToken()}`, 'Content-Type': 'application/gzip' },
		body: tarGz([{ path: 'index.html', body: `<!doctype html><html><body><h1>${marker}</h1></body></html>` }]),
		signal: AbortSignal.timeout(120000),
	})
	const body = (await response.json().catch(() => null)) as { number?: number } | null
	if (response.status !== 201 || body?.number === undefined) {
		throw new Error(`the site deploy answered ${response.status}: ${JSON.stringify(body)}`)
	}
	return body.number
}

// createUser makes a confirmed user with a password, through the project's own
// auth and its secret key: the account the upgrade has to keep. A sign-up would
// wait for a mail, and what the test needs is the password.
export async function createUser(keys: Keys, email: string, password: string): Promise<string> {
	const admin = createClient(keys.projectUrl, keys.secretKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
	const { data, error } = await admin.auth.admin.createUser({ email, password, email_confirm: true })
	if (error !== null) throw new Error(`createUser for ${email}: ${error.message}`)
	if (data.user === null) throw new Error(`createUser for ${email} returned no user`)
	return data.user.id
}

// signedInWithPassword signs in with an address and a password, which is what
// has to work after the upgrade with the password set before it.
export async function signedInWithPassword(keys: Keys, email: string, password: string): Promise<SupabaseClient> {
	const supabase = client(keys)
	const { data, error } = await supabase.auth.signInWithPassword({ email, password })
	if (error !== null) throw new Error(`signInWithPassword for ${email}: ${error.message}`)
	if (data.user === null) throw new Error(`signInWithPassword for ${email} returned no user`)
	return supabase
}

// functionsDir is where the CLI keeps a function of its own, made for this test
// so the answer carries the secret the test set.
export function writeFunction(workdir: string): void {
	const directory = join(workdir, 'supabase', 'functions', 'upgradeanswer')
	mkdirSync(directory, { recursive: true })
	writeFileSync(
		join(directory, 'index.ts'),
		`Deno.serve(() => new Response(
	JSON.stringify({ secret: Deno.env.get("${secretName}") ?? "unset", kept: true }),
	{ headers: { "Content-Type": "application/json" } },
))\n`,
	)
}

// podReport is what the project's namespace holds right now, for a failure that
// has to say why the project did not come up.
export function podReport(ref: string): string {
	const pods = spawnSync('kubectl', ['get', 'pods', '-n', ref, '-o', 'wide'], {
		encoding: 'utf8',
		env: { ...process.env, KUBECONFIG: target.kubeconfigPath() },
	})
	if (pods.status !== 0) return `\nkubectl get pods -n ${ref}: ${pods.stderr ?? ''}`
	const events = spawnSync(
		'kubectl',
		['get', 'events', '-n', ref, '--sort-by=.lastTimestamp'],
		{ encoding: 'utf8', env: { ...process.env, KUBECONFIG: target.kubeconfigPath() } },
	)
	return `\nthe pods of ${ref}:\n${pods.stdout}\nthe events of ${ref}:\n${(events.stdout ?? '').split('\n').slice(-15).join('\n')}`
}

export { repoRoot, sibillaPath, target }
