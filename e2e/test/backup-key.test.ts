// Changing the backup key (decision 0024): a restore with the new private key
// alone brings everything back, and the old one is refused on the new chain.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, before, test } from 'node:test'
import { repoRoot, type ProjectKeys } from '../src/env.ts'
import { sleep } from '../src/clients.ts'
import { createProject, deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

const backupDir = join(repoRoot, '.cache', 'local-env', 'backup')
const keyA = { public: join(backupDir, 'public-key.asc'), private: join(backupDir, 'private-key.asc') }
const skip = !existsSync(keyA.private) ? 'the target has no local S3 and backup key pair' : false

type Run = { status: number | null; stdout: string; stderr: string }

function kubectl(args: string[], input?: string): Run {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		input,
		env: { ...process.env, KUBECONFIG: target().kubeconfigPath() },
		maxBuffer: 64 * 1024 * 1024,
	})
	return { status: result.status, stdout: result.stdout ?? '', stderr: result.stderr ?? '' }
}

function must(run: Run, what: string): string {
	assert.equal(run.status, 0, `${what} failed: ${run.stderr || run.stdout}`)
	return run.stdout
}

const dbPod = (ref: string): string => `${ref}-supabase-project-postgres-0`

function sql(ref: string, query: string): string {
	return must(kubectl(['exec', '-n', ref, dbPod(ref), '-c', 'postgres', '--', 'psql', '-X', '-v', 'ON_ERROR_STOP=1',
		'-U', 'supabase_admin', '-d', 'postgres', '-tAc', query]), `SQL on ${ref}: ${query}`).trim()
}

function admin(args: string[], input?: string): Run {
	const run = kubectl(['exec', '-i', '-n', 'sibilla-system', 'deploy/sibilla-api', '--', '/sibilla-api', 'admin', ...args], input)
	console.log(`   > admin ${args.join(' ')} exited ${run.status}\n${(run.stdout + run.stderr).replace(/^/gm, '     | ')}`)
	return run
}

function fingerprint(file: string): string {
	return must(admin(['backup-key', 'fingerprint'], readFileSync(file, 'utf8')), `the fingerprint of ${file}`).trim()
}

type Status = {
	state: string
	key?: string
	wal: { last_pushed?: string; spooled: number }
	base_backups: { newest?: string; newest_key?: string; running: boolean }
	bundle: { key?: string; uploaded?: string }
}

// status asks the API once more after a dropped connection: the API has just
// restarted for the new key.
async function status(ref: string): Promise<Status | undefined> {
	try {
		return await statusOnce(ref)
	} catch {
		await sleep(3000)
		return await statusOnce(ref)
	}
}

async function statusOnce(ref: string): Promise<Status | undefined> {
	const response = await fetch(`${target().apiUrl}/platform/projects/${ref}/backups`, {
		headers: { Authorization: `Bearer ${target().platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(response.status, 200, `GET backups answered ${response.status}`)
	return ((await response.json()) as { status?: Status }).status
}

async function waitFor(what: string, seconds: number, check: () => Promise<boolean>): Promise<void> {
	const deadline = Date.now() + seconds * 1000
	const safely = async (): Promise<boolean> => await check().catch(() => false)
	while (!(await safely())) {
		if (Date.now() > deadline) throw new Error(`${what}: not after ${seconds} s`)
		await sleep(3000)
	}
}

async function waitPushed(ref: string): Promise<void> {
	const segment = sql(ref, 'select pg_walfile_name(pg_current_wal_lsn())')
	sql(ref, 'select pg_switch_wal()')
	await waitFor(`segment ${segment} on S3`, 180, async () => {
		const current = await status(ref)
		return current !== undefined && (current.wal.last_pushed ?? '') >= segment && current.wal.spooled === 0
	})
}

// useKey puts a public key in the platform's backup Secret and restarts the API,
// which reads it at start and moves every project to it, as an upgrade does.
function useKey(publicKey: string): void {
	const data = Buffer.from(readFileSync(publicKey)).toString('base64')
	must(kubectl(['patch', 'secret', '-n', 'sibilla-system', 'sibilla-backup', '--type', 'merge', '-p',
		JSON.stringify({ data: { 'public-key.asc': data } })]), 'writing the backup key')
	must(kubectl(['rollout', 'restart', '-n', 'sibilla-system', 'deployment/sibilla-api']), 'restarting the API')
	must(kubectl(['rollout', 'status', '-n', 'sibilla-system', 'deployment/sibilla-api', '--timeout=300s']), 'the API back')
}

// waitRekeyed is what the install runs after a key change. Exit 3 is an API pod
// from before the restart, still on its way out.
async function waitRekeyed(key: string): Promise<Run> {
	for (let attempt = 0; ; attempt++) {
		const run = admin(['backup-key', 'wait', '--key', key, '--timeout', '15m'])
		if (run.status !== 3 || attempt === 6) return run
		await sleep(10000)
	}
}

function restore(privateKey: string, args: string[]): Run {
	return admin(['restore', '--key', '-', ...args], readFileSync(privateKey, 'utf8'))
}

function projectRefs(): string[] {
	return must(kubectl(['get', 'namespaces', '-l', 'sibilla.dev/project=true', '-o', 'jsonpath={.items[*].metadata.name}']), 'list namespaces')
		.split(/\s+/)
		.filter(Boolean)
}

let source: ProjectKeys
const made: string[] = []
let work = ''
let keyB = { public: '', private: '' }
let fingerprintA = ''
let fingerprintB = ''
let changed = false

before(async () => {
	if (skip) return
	work = mkdtempSync(join(tmpdir(), 'sibilla-key-b-'))
	const gnupg = join(work, 'gnupg')
	const gpg = (args: string[]): string => {
		const run = spawnSync('gpg', ['--batch', '--quiet', '--homedir', gnupg, ...args], { encoding: 'utf8' })
		assert.equal(run.status, 0, `gpg ${args.join(' ')}: ${run.stderr}`)
		return run.stdout
	}
	spawnSync('mkdir', ['-m', '700', gnupg])
	gpg(['--passphrase', '', '--quick-gen-key', 'Sibilla test backups B', 'default', 'default', 'never'])
	keyB = { public: join(work, 'public-b.asc'), private: join(work, 'private-b.asc') }
	gpg(['--armor', '--output', keyB.public, '--export', 'Sibilla test backups B'])
	gpg(['--armor', '--output', keyB.private, '--export-secret-keys', 'Sibilla test backups B'])
	spawnSync('gpgconf', ['--homedir', gnupg, '--kill', 'gpg-agent'])
	source = await createProject(`e2e-backup-key-${process.pid}`)
	made.push(source.projectRef)
})

after(async () => {
	if (skip) return
	if (changed) {
		useKey(keyA.public)
		const run = await waitRekeyed(fingerprintA)
		if (run.status !== 0) console.log('   > the projects did not all go back to key A')
	}
	for (const ref of made) {
		await deleteProject(ref).catch((error) => console.log(`   > cannot delete ${ref}: ${error}`))
	}
	if (work !== '') rmSync(work, { recursive: true, force: true })
})

test('the backups start on key A, and the API says so', { skip }, async () => {
	const ref = source.projectRef
	fingerprintA = fingerprint(keyA.public)
	fingerprintB = fingerprint(keyB.public)
	assert.notEqual(fingerprintA, fingerprintB)
	await waitFor('the backups of the project working on key A', 600, async () => {
		const current = await status(ref)
		return current?.state === 'ok' && current.base_backups.newest_key === fingerprintA && current.bundle.key === fingerprintA
	})
	sql(ref, "create table public.rows (id bigserial primary key, side text not null); insert into public.rows (side) select 'before' from generate_series(1, 25)")
	await waitPushed(ref)
})

test('a new key: a full base backup and a copy of the keys with it for every project, printed by the wait', { skip }, async () => {
	const ref = source.projectRef
	const before = (await status(ref))?.base_backups.newest ?? ''
	changed = true
	const started = Date.now()
	useKey(keyB.public)
	const run = await waitRekeyed(fingerprintB)
	console.log(`   > the key change took ${Math.round((Date.now() - started) / 1000)} s`)
	assert.equal(run.status, 0, 'the wait did not finish')
	const line = new RegExp(`^  ${ref}: base backup (base_\\S+), keys (\\S+)$`, 'm').exec(run.stdout)
	assert.ok(line, `the wait did not print ${ref}'s new base backup`)
	const newest = line[1] ?? ''
	assert.notEqual(newest, before, 'the base backup is the one from before the change')
	assert.ok(!newest.includes('_D_'), `the base backup after the change is a delta: ${newest}`)
	const current = await status(ref)
	assert.equal(current?.key, fingerprintB)
	assert.equal(current?.base_backups.newest_key, fingerprintB)
	assert.equal(current?.bundle.key, fingerprintB)

	const again = await waitRekeyed(fingerprintB)
	assert.equal(again.status, 0)
	assert.equal((await status(ref))?.base_backups.newest, newest, 'a second wait on the same key made another base backup')
	sql(ref, "insert into public.rows (side) select 'after' from generate_series(1, 15)")
	await waitPushed(ref)
})

test('a restore with only the new private key brings back the rows from before and after the change', { skip }, async () => {
	const ref = source.projectRef
	const run = restore(keyB.private, ['--project', ref, '--to', 'latest'])
	assert.equal(run.status, 0, 'the restore with key B failed')
	const restored = /^\s+ref: ([a-z]{20})$/m.exec(run.stdout)?.[1] ?? ''
	assert.ok(restored !== '', 'the restore printed no new ref')
	made.push(restored)
	assert.equal(sql(restored, "select count(*) filter (where side = 'before') || ' ' || count(*) filter (where side = 'after') from public.rows"), '25 15')
})

test('a restore with the old private key on the new chain is refused before anything is created, naming both keys', { skip }, async () => {
	const ref = source.projectRef
	const refsBefore = projectRefs()
	const run = restore(keyA.private, ['--project', ref, '--to', 'latest'])
	assert.notEqual(run.status, 0, 'a restore with key A went ahead')
	assert.match(run.stderr, new RegExp(`refused, nothing was created: the base backup base_\\S+ is encrypted with the key ${fingerprintB.slice(-16)}, and the private key given is ${fingerprintA.slice(-16)}`))
	assert.deepEqual(projectRefs().filter((name) => !refsBefore.includes(name)), [], 'the refused restore left a namespace behind')
})
