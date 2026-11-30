// Backups to S3 and the restore of decision 0024, on a project of their own: the
// sidecar pushes, the status says so, a restore to a second brings back the rows
// before it and the same keys, and the ways a restore must refuse or fail do.
// The Storage files come back with the database. Last, the backup key changes: a restore with the new private key alone brings
// everything back, and the old one is refused on the new chain.

import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { randomBytes, randomUUID } from 'node:crypto'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, before, test } from 'node:test'
import { createClient } from '@supabase/supabase-js'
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

// walg runs wal-g in the project's backup sidecar, with exactly what it holds.
function walg(ref: string, args: string[], input?: string): Run {
	return kubectl(['exec', '-i', '-n', ref, dbPod(ref), '-c', 'backup', '--', 'sibilla-backup', 'wal-g', ...args], input)
}

// rawObject and putObject move an object's bytes as they are in the bucket,
// still encrypted, so a test can take one away or damage it and put it back.
function rawObject(ref: string, path: string): Buffer {
	const run = spawnSync('kubectl', ['exec', '-n', ref, dbPod(ref), '-c', 'backup', '--', 'sibilla-backup', 'wal-g', 'st', 'cat', path],
		{ env: { ...process.env, KUBECONFIG: target().kubeconfigPath() }, maxBuffer: 256 * 1024 * 1024 })
	assert.equal(run.status, 0, `reading ${path} failed: ${run.stderr}`)
	return run.stdout
}

function putObject(ref: string, path: string, bytes: Buffer): void {
	const run = spawnSync('kubectl', ['exec', '-i', '-n', ref, dbPod(ref), '-c', 'backup', '--', 'sibilla-backup', 'wal-g', 'st', 'put',
		'--no-compress', '--no-encrypt', '--force', '--read-stdin', path], { env: { ...process.env, KUBECONFIG: target().kubeconfigPath() }, input: bytes })
	assert.equal(run.status, 0, `writing ${path} failed: ${run.stderr}`)
}

function admin(args: string[], input?: string): Run {
	const run = kubectl(['exec', '-i', '-n', 'sibilla-system', 'deploy/sibilla-api', '--', '/sibilla-api', 'admin', ...args], input)
	console.log(`   > admin ${args.join(' ')} exited ${run.status}\n${(run.stdout + run.stderr).replace(/^/gm, '     | ')}`)
	return run
}

function restore(privateKey: string, args: string[]): Run {
	return admin(['restore', '--key', '-', ...args], readFileSync(privateKey, 'utf8'))
}

function fingerprint(file: string): string {
	return must(admin(['backup-key', 'fingerprint'], readFileSync(file, 'utf8')), `the fingerprint of ${file}`).trim()
}

type Status = {
	state: string
	key?: string
	problems: string[] | null
	window_to: string | null
	wal: { closed_at: string | null; spooled: number; last_pushed?: string }
	base_backups: { count: number; newest?: string; newest_key?: string; running: boolean }
	bundle: { key?: string; uploaded?: string }
}

type FilesStatus = { reachable: boolean; problem?: string; status?: { state: string; manifest_at: string | null; files: number } }

type Backups = { enabled: boolean; reachable: boolean; status?: Status; files?: FilesStatus }

// backups asks the API, once more after a dropped connection: the API restarts
// when the key changes.
async function backups(ref: string): Promise<Backups> {
	try {
		return await backupsOnce(ref)
	} catch {
		await sleep(3000)
		return await backupsOnce(ref)
	}
}

async function backupsOnce(ref: string): Promise<Backups> {
	const response = await fetch(`${target().apiUrl}/platform/projects/${ref}/backups`, {
		headers: { Authorization: `Bearer ${target().platformToken()}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(response.status, 200, `GET backups answered ${response.status}`)
	return (await response.json()) as Backups
}

async function waitFor(what: string, seconds: number, check: () => Promise<boolean>): Promise<void> {
	const deadline = Date.now() + seconds * 1000
	const safely = async (): Promise<boolean> => await check().catch(() => false)
	while (!(await safely())) {
		if (Date.now() > deadline) throw new Error(`${what}: not after ${seconds} s`)
		await sleep(3000)
	}
}

// waitPushed switches to a new segment and waits until the sidecar has every
// segment up to it on S3.
async function waitPushed(ref: string): Promise<void> {
	const segment = sql(ref, 'select pg_walfile_name(pg_current_wal_lsn())')
	sql(ref, 'select pg_switch_wal()')
	await waitFor(`segment ${segment} on S3`, 180, async () => {
		const status = (await backups(ref)).status
		return status !== undefined && (status.wal.last_pushed ?? '') >= segment && status.wal.spooled === 0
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

function projectRefs(): string[] {
	return must(kubectl(['get', 'namespaces', '-l', 'sibilla.dev/project=true', '-o', 'jsonpath={.items[*].metadata.name}']), 'list namespaces')
		.split(/\s+/)
		.filter(Boolean)
}

function restoredRef(run: Run): string {
	const match = /^\s+ref: ([a-z]{20})$/m.exec(run.stdout)
	assert.ok(match, `the restore printed no new ref:\n${run.stdout}${run.stderr}`)
	return match[1] ?? ''
}

let source: ProjectKeys
const made: string[] = []
let target_: string
let before_ = 0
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
	source = await createProject(`e2e-backups-${process.pid}`)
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

test('a new project is backed up on key A: a base backup, its WAL and its keys reach S3, and the API says so', { skip }, async () => {
	const ref = source.projectRef
	fingerprintA = fingerprint(keyA.public)
	fingerprintB = fingerprint(keyB.public)
	assert.notEqual(fingerprintA, fingerprintB)
	await waitFor('the backups of a new project working on key A', 600, async () => {
		const current = (await backups(ref)).status
		return current?.state === 'ok' && current.base_backups.newest_key === fingerprintA && current.bundle.key === fingerprintA
	})
	const status = (await backups(ref)).status
	assert.ok(status !== undefined && status.base_backups.count >= 1, 'no base backup')
	assert.ok(status.window_to !== null, 'no restore window')
})

test('the server cannot decrypt its own backups', { skip }, async () => {
	const ref = source.projectRef
	const listing = must(walg(ref, ['st', 'ls', 'wal_005/']), 'listing the WAL')
	const object = listing.split('\n').map((line) => line.trim().split(/\s+/).at(-1) ?? '').find((name) => /^[0-9A-F]{24}\.zst$/.test(name))
	assert.ok(object, `no WAL segment in the listing:\n${listing}`)
	const read = walg(ref, ['st', 'cat', '--decrypt', `wal_005/${object}`])
	assert.notEqual(read.status, 0, 'the sidecar decrypted a WAL segment with what it holds')
	assert.match(read.stderr, /openpgp/i, `the refusal is not OpenPGP's: ${read.stderr}`)
	const settings = must(kubectl(['get', 'secret', '-n', ref, 'sibilla-backup', '-o', 'jsonpath={.data}']), 'the project backup Secret')
	assert.ok(!settings.includes('private-key'), 'the project namespace holds a private key')
})

test('a restore to a second brings back the rows before it, none after, the same keys, a clean and writable database', { skip }, async () => {
	const ref = source.projectRef
	sql(ref, "create table public.ticks (id bigserial primary key, at timestamptz not null default clock_timestamp()); select vault.create_secret('backup-e2e-vault-value', 'backup_e2e')")
	// A row a second, from a session in the pod, for forty seconds.
	const writer = spawn('kubectl', ['exec', '-n', ref, dbPod(ref), '-c', 'postgres', '--', 'psql', '-X', '-U', 'supabase_admin', '-d', 'postgres', '-c',
		'do $$ begin for i in 1..40 loop insert into public.ticks default values; commit; perform pg_sleep(1); end loop; end $$'],
	{ env: { ...process.env, KUBECONFIG: target().kubeconfigPath() }, stdio: 'ignore' })
	await new Promise((resolve) => writer.on('exit', resolve))
	const count = Number(sql(ref, 'select count(*) from public.ticks'))
	assert.ok(count >= 35, `only ${count} rows were written`)
	// Halfway between the 20th and the 21st row, so no commit sits on the boundary.
	target_ = sql(ref, `select to_char((a.at + (b.at - a.at) / 2) at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
		from public.ticks a, public.ticks b where a.id = 20 and b.id = 21`)
	before_ = Number(sql(ref, `select count(*) from public.ticks where at < '${target_}'`))
	assert.equal(before_, 20)
	await waitPushed(ref)

	const refsBefore = projectRefs()
	const run = restore(keyA.private, ['--project', ref, '--to', target_])
	assert.equal(run.status, 0, 'the restore failed')
	const restored = restoredRef(run)
	made.push(restored)
	assert.ok(!refsBefore.includes(restored), 'the restore reused a namespace')

	assert.equal(Number(sql(restored, `select count(*) from public.ticks where at < '${target_}'`)), before_, 'the rows before the target')
	assert.equal(Number(sql(restored, `select count(*) from public.ticks where at >= '${target_}'`)), 0, 'rows after the target came back')
	const checked = sql(restored, `create extension if not exists amcheck; select count(bt_index_check(c.oid, true)) from pg_index i
		join pg_class c on c.oid = i.indexrelid join pg_am a on a.oid = c.relam
		where a.amname = 'btree' and c.relkind = 'i' and i.indisvalid and c.relpersistence <> 't'`)
	assert.ok(Number(checked.split('\n').at(-1)) > 100, `amcheck checked ${checked} indexes`)
	sql(restored, 'insert into public.ticks default values')
	assert.equal(sql(restored, "select decrypted_secret from vault.decrypted_secrets where name = 'backup_e2e'"), 'backup-e2e-vault-value')

	// The app's own configuration, the old publishable key, against the new address.
	const app = createClient(target().projectUrl(restored), source.publishableKey, { auth: { persistSession: false, autoRefreshToken: false } })
	const read = await app.from('ticks').select('id').lt('at', target_)
	assert.equal(read.error, null, `the old publishable key cannot read the restored project: ${read.error?.message}`)
	assert.equal(read.data?.length, before_)
	assert.ok(!(must(kubectl(['get', 'secrets', '-n', restored, '-o', 'name']), 'secrets').includes('sibilla-restore')),
		'the private key is still in the restored namespace')
})

test('Storage files uploaded through the Storage API reach a manifest and come back, the same bytes and types, with a restore', { skip }, async () => {
	const ref = source.projectRef
	const options = { auth: { persistSession: false, autoRefreshToken: false } }
	const admin = createClient(source.projectUrl, source.secretKey, options)
	const bucketName = `backup-files-${process.pid}`
	const created = await admin.storage.createBucket(bucketName, { public: false })
	assert.equal(created.error, null, `creating the bucket failed: ${created.error?.message}`)
	const files = new Map<string, { bytes: Buffer; type: string }>([
		['notes/hello.txt', { bytes: Buffer.from(`hello ${randomUUID()}`), type: 'text/plain' }],
		['images/noise.png', { bytes: randomBytes(256 * 1024), type: 'image/png' }],
	])
	for (const [path, file] of files) {
		const upload = await admin.storage.from(bucketName).upload(path, file.bytes, { contentType: file.type })
		assert.equal(upload.error, null, `uploading ${path} failed: ${upload.error?.message}`)
	}
	const uploadedAt = Date.now()
	await waitFor('a manifest of the Storage files holding the uploads', 300, async () => {
		const status = (await backups(ref)).files?.status
		return status?.state === 'ok' && status.manifest_at !== null && Date.parse(status.manifest_at) > uploadedAt && status.files >= files.size
	})
	await waitPushed(ref)

	const run = restore(keyA.private, ['--project', ref, '--to', 'latest'])
	assert.equal(run.status, 0, 'the restore failed')
	assert.match(run.stdout, /Storage files from the manifest \S+, taken at \S+: \d+ files/)
	const restored = restoredRef(run)
	made.push(restored)
	const client = createClient(target().projectUrl(restored), source.secretKey, options)
	for (const [path, file] of files) {
		const download = await client.storage.from(bucketName).download(path)
		assert.equal(download.error, null, `downloading ${path} from the restored project failed: ${download.error?.message}`)
		assert.ok(download.data !== null && Buffer.from(await download.data.arrayBuffer()).equals(file.bytes), `${path} came back changed`)
		assert.equal(download.data?.type, file.type, `${path} came back with another content type`)
	}
})

test('a restore through a hole in the WAL is refused before anything is created, naming the segment', { skip }, async () => {
	const ref = source.projectRef
	const listing = must(walg(ref, ['st', 'ls', 'wal_005/']), 'listing the WAL')
	const segments = listing.split('\n').map((line) => line.trim().split(/\s+/).at(-1) ?? '').filter((n) => /^[0-9A-F]{24}\.zst$/.test(n)).sort()
	assert.ok(segments.length >= 3, `too few segments: ${segments.join(' ')}`)
	const hole = segments[segments.length - 2] ?? ''
	console.log(`   > taking ${hole} out of the bucket`)
	const bytes = rawObject(ref, `wal_005/${hole}`)
	must(walg(ref, ['st', 'rm', `wal_005/${hole}`]), 'removing the segment')
	try {
		const refsBefore = projectRefs()
		const run = restore(keyA.private, ['--project', ref, '--to', 'latest'])
		assert.notEqual(run.status, 0, 'a restore through a hole went ahead')
		assert.match(run.stderr, new RegExp(`refused, nothing was created: .*${hole.replace('.zst', '')}`))
		const left = projectRefs().filter((ref) => !refsBefore.includes(ref))
		assert.deepEqual(left, [], 'the refused restore left a namespace behind')
	} finally {
		putObject(ref, `wal_005/${hole}`, bytes)
	}
})

test('a restore from a corrupted object fails within its timeout, naming the object', { skip }, async () => {
	const ref = source.projectRef
	const status = (await backups(ref)).status
	const backupName = status?.base_backups.newest ?? ''
	assert.ok(backupName.startsWith('base_'), 'no base backup to corrupt')
	const parts = must(walg(ref, ['st', 'ls', `basebackups_005/${backupName}/tar_partitions/`]), 'listing the backup')
	const part = parts.split('\n').map((line) => line.trim().split(/\s+/).at(-1) ?? '').find((n) => n.startsWith('part_'))
	assert.ok(part, `no part in ${parts}`)
	const path = `basebackups_005/${backupName}/tar_partitions/${part}`
	const original = rawObject(ref, path)
	const broken = Buffer.from(original)
	const middle = Math.floor(broken.length / 2)
	broken[middle] = (broken[middle] ?? 0) ^ 0x01
	putObject(ref, path, broken)
	try {
		const started = Date.now()
		const run = restore(keyA.private, ['--project', ref, '--to', 'latest', '--fetch-timeout', '30s'])
		const seconds = (Date.now() - started) / 1000
		assert.notEqual(run.status, 0, 'a restore from a corrupted backup went ahead')
		assert.ok(seconds < 4 * 60, `the failure took ${seconds} s`)
		assert.match(run.stderr, new RegExp(backupName), 'the failure does not name the backup')
		assert.match(run.stderr, /did not finish in time|corrupt/i)
	} finally {
		putObject(ref, path, original)
	}
})

test('with S3 away the project keeps writing, the status shows the backlog, and it catches up alone', { skip }, async () => {
	const ref = source.projectRef
	try {
		must(kubectl(['scale', '-n', 'sibilla-dev-s3', 'deployment/garage', '--replicas=0']), 'stopping S3')
		for (let segment = 0; segment < 3; segment++) {
			sql(ref, 'insert into public.ticks default values; select pg_switch_wal()')
		}
		await waitFor('the status showing the backlog', 420, async () => {
			const status = (await backups(ref)).status
			return status !== undefined && status.state === 'failing' && status.wal.spooled > 0 &&
				(status.problems ?? []).some((problem) => problem.startsWith('pushing WAL to S3 fails') || problem.includes('wait in the spool'))
		})
		const shown = (await backups(ref)).status
		console.log(`   > with S3 away: ${shown?.wal.spooled} segments spooled, ${JSON.stringify(shown?.problems)}`)
		const rows = Number(sql(ref, 'select count(*) from public.ticks'))
		sql(ref, 'insert into public.ticks default values')
		assert.equal(Number(sql(ref, 'select count(*) from public.ticks')), rows + 1, 'the project stopped writing')
	} finally {
		must(kubectl(['scale', '-n', 'sibilla-dev-s3', 'deployment/garage', '--replicas=1']), 'starting S3')
		must(kubectl(['rollout', 'status', '-n', 'sibilla-dev-s3', 'deployment/garage', '--timeout=300s']), 'S3 back')
	}
	await waitFor('the backlog drained', 600, async () => {
		const status = (await backups(ref)).status
		return status !== undefined && status.state === 'ok' && status.wal.spooled === 0
	})
})

test('the platform database dump is encrypted and restores by the documented steps', { skip }, async () => {
	const job = `dump-e2e-${process.pid}`
	must(kubectl(['create', 'job', '-n', 'sibilla-system', job, '--from=cronjob/sibilla-platform-dump']), 'starting the dump')
	try {
		must(kubectl(['wait', '-n', 'sibilla-system', `job/${job}`, '--for=condition=Complete', '--timeout=300s']), 'the dump')
		const logged = must(kubectl(['logs', '-n', 'sibilla-system', `job/${job}`, '-c', 'upload']), 'the dump log')
		const object = /dumped to (\S+)/.exec(logged)?.[1]
		assert.ok(object, `the dump printed no object: ${logged}`)

		// docs/install.md: download with any S3 client, decrypt with the private
		// key on your computer, pg_restore into the platform's database.
		const work = mkdtempSync(join(tmpdir(), 'sibilla-dump-'))
		const forward = spawn('kubectl', ['port-forward', '-n', 'sibilla-dev-s3', 'service/s3', '39391:3900'],
			{ env: { ...process.env, KUBECONFIG: target().kubeconfigPath() }, stdio: 'ignore' })
		try {
			await sleep(3000)
			const aws = spawnSync('aws', ['s3', 'cp', `s3://sibilla-backups/${object}`, join(work, 'platform.dump.gpg'), '--endpoint-url', 'http://127.0.0.1:39391'], {
				encoding: 'utf8',
				env: {
					...process.env,
					AWS_ACCESS_KEY_ID: readFileSync(join(backupDir, 's3-access'), 'utf8').trim(),
					AWS_SECRET_ACCESS_KEY: readFileSync(join(backupDir, 's3-secret'), 'utf8').trim(),
					AWS_DEFAULT_REGION: 'garage',
				},
			})
			assert.equal(aws.status, 0, `aws s3 cp failed: ${aws.stderr}`)
			assert.ok(!readFileSync(join(work, 'platform.dump.gpg')).subarray(0, 5).equals(Buffer.from('PGDMP')), 'the dump is not encrypted')
			const gnupg = mkdtempSync(join(tmpdir(), 'sibilla-gnupg-'))
			const gpg = (args: string[]): Run => {
				const run = spawnSync('gpg', ['--batch', '--quiet', '--homedir', gnupg, ...args], { encoding: 'utf8' })
				return { status: run.status, stdout: run.stdout, stderr: run.stderr }
			}
			must(gpg(['--import', keyA.private]), 'gpg --import')
			must(gpg(['--output', join(work, 'platform.dump'), '--decrypt', join(work, 'platform.dump.gpg')]), 'gpg --decrypt')
			spawnSync('gpgconf', ['--homedir', gnupg, '--kill', 'gpg-agent'])
			rmSync(gnupg, { recursive: true, force: true })

			const scratch = 'sibilla_restore_e2e'
			const db = (args: string[], input?: Buffer): Run => {
				const run = spawnSync('kubectl', ['exec', '-i', '-n', 'sibilla-system', 'sibilla-db-0', '--', ...args],
					{ env: { ...process.env, KUBECONFIG: target().kubeconfigPath() }, input, encoding: 'buffer', maxBuffer: 256 * 1024 * 1024 })
				return { status: run.status, stdout: run.stdout.toString(), stderr: run.stderr.toString() }
			}
			must(db(['psql', '-U', 'sibilla', '-d', 'sibilla', '-c', `drop database if exists ${scratch}`]), 'drop')
			must(db(['psql', '-U', 'sibilla', '-d', 'sibilla', '-c', `create database ${scratch}`]), 'create')
			must(kubectl(['cp', join(work, 'platform.dump'), 'sibilla-system/sibilla-db-0:/tmp/platform.dump']), 'kubectl cp')
			must(db(['pg_restore', '--no-owner', '-U', 'sibilla', '-d', scratch, '/tmp/platform.dump']), 'pg_restore')
			db(['rm', '-f', '/tmp/platform.dump'])
			const restored = must(db(['psql', '-U', 'sibilla', '-d', scratch, '-tAc', 'select count(*) from projects']), 'count').trim()
			const live = must(db(['psql', '-U', 'sibilla', '-d', 'sibilla', '-tAc', 'select count(*) from projects']), 'count').trim()
			assert.ok(Number(restored) > 0 && Number(restored) <= Number(live), `the dump has ${restored} projects, the database ${live}`)
			must(db(['psql', '-U', 'sibilla', '-d', 'sibilla', '-c', `drop database ${scratch}`]), 'drop')
		} finally {
			forward.kill()
			rmSync(work, { recursive: true, force: true })
		}
	} finally {
		kubectl(['delete', 'job', '-n', 'sibilla-system', job, '--wait=false'])
	}
})

test('a new key: a full base backup and a copy of the keys with it for every project, printed by the wait', { skip }, async () => {
	const ref = source.projectRef
	sql(ref, "create table public.rows (id bigserial primary key, side text not null); insert into public.rows (side) select 'before' from generate_series(1, 25)")
	await waitPushed(ref)
	const before = (await backups(ref)).status?.base_backups.newest ?? ''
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
	const current = (await backups(ref)).status
	assert.equal(current?.key, fingerprintB)
	assert.equal(current?.base_backups.newest_key, fingerprintB)
	assert.equal(current?.bundle.key, fingerprintB)

	const again = await waitRekeyed(fingerprintB)
	assert.equal(again.status, 0)
	assert.equal((await backups(ref)).status?.base_backups.newest, newest, 'a second wait on the same key made another base backup')
	sql(ref, "insert into public.rows (side) select 'after' from generate_series(1, 15)")
	await waitPushed(ref)
})

test('a restore with only the new private key brings back the rows from before and after the change', { skip }, async () => {
	const ref = source.projectRef
	const run = restore(keyB.private, ['--project', ref, '--to', 'latest'])
	assert.equal(run.status, 0, 'the restore with key B failed')
	const restored = restoredRef(run)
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
