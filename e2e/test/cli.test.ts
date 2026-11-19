// The CLI applies the schema and lists it against the linked project through the
// platform's 5432 router. A bare --remote is the linked project; no URL is
// passed anywhere, and no database password: the CLI mints a login role
// through POST /v1/projects/{ref}/cli/login-role.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli, lastJsonLine } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'

type PushOutput = { upToDate?: boolean; migrations?: string[]; message?: string }
type ListOutput = { migrations?: { local?: string; remote?: string }[] }

const migration = '20260101000000'

// The pulled migration schema-formats its SQL (uppercase keywords, quoted
// identifiers), so the check matches the CLI's own rendering, not the file
// we pushed.
const createNotes = 'CREATE TABLE "public"."notes"'

// A linked project in a throwaway copy of e2e/supabase: link writes
// supabase/.temp, which must never land in the repository.
function linkedProject(): { workdir: string; profile: string; token: string } {
	const { projectRef, platformToken, cliProfile } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-push-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })

	const linked = cli(['link', '--project-ref', projectRef], {
		profile: cliProfile,
		token: platformToken,
		workdir,
	})
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	assert.equal(readdirSync(join(workdir, 'supabase')).includes('.temp'), true, 'link wrote no supabase/.temp')

	return { workdir, profile: cliProfile, token: platformToken }
}

// dbEnv is the CLI's environment with no database password in it, whatever a
// developer's shell carries: the CLI has to mint a login role, which is the
// whole point of that route.
function dbEnv(): NodeJS.ProcessEnv {
	return Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('SUPABASE_DB_')))
}

test('the CLI applies the migrations and a second push finds nothing to apply', () => {
	const { workdir, profile, token } = linkedProject()
	const options = { workdir, profile, token, env: dbEnv() }

	const first = cli(['db', 'push', '--remote', '--yes'], options)
	assert.equal(first.status, 0, `db push exited ${first.status}:\n${first.output}`)
	const firstOutput = lastJsonLine(first.output) as PushOutput
	assert.equal(firstOutput.upToDate, false, `the first push did not apply anything:\n${first.output}`)
	assert.deepEqual(firstOutput.migrations, [`${migration}_notes.sql`], `the first push applied other migrations:\n${first.output}`)

	const second = cli(['db', 'push', '--remote', '--yes'], options)
	assert.equal(second.status, 0, `the second db push exited ${second.status}:\n${second.output}`)
	const secondOutput = lastJsonLine(second.output) as PushOutput
	assert.equal(secondOutput.upToDate, true, `the second push still had work to do:\n${second.output}`)
	assert.deepEqual(secondOutput.migrations, [], `the second push applied ${JSON.stringify(secondOutput.migrations)}`)
})

test('the CLI lists the migration as applied on the database', () => {
	const { workdir, profile, token } = linkedProject()

	const result = cli(['migration', 'list', '--remote'], { workdir, profile, token, env: dbEnv() })
	assert.equal(result.status, 0, `migration list exited ${result.status}:\n${result.output}`)
	const listed = lastJsonLine(result.output) as ListOutput
	const row = (listed.migrations ?? []).find((entry) => entry.local === migration)
	assert.ok(row !== undefined, `migration list has no row for ${migration}:\n${result.output}`)
	assert.equal(row.remote, migration, `migration list shows ${migration} as not applied:\n${result.output}`)
})

// A pulled migration file: <timestamp>_remote_schema.sql by default, with the
// statement that creates the notes table the push applied before it.
type PullOutput = { files?: string[]; version?: string }
// Wrong on purpose: entries with a version on only one side are divergences,
// not both sides filled.
type PullHistory = { migrations?: { local?: string; remote?: string }[] }

test('the CLI pulls the linked project\'s schema', () => {
	const { projectRef, platformToken, cliProfile } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-pull-'))
	// A fresh copy of the project's directory with the migration removed, so
	// there is a schema to pull and nothing local to compare against.
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	rmSync(join(workdir, 'supabase', 'migrations', `${migration}_notes.sql`))

	const options = { workdir, profile: cliProfile, token: platformToken, env: dbEnv() }
	const linked = cli(['link', '--project-ref', projectRef], options)
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)

	// The pull refuses to run while the remote history has a version no local
	// file carries, and the pushed migration was deleted on purpose above. The
	// CLI documents the repair as the way out: mark the remote entry reverted
	// and pull, which rewrites the schema as a fresh migration.
	const repair = cli(['migration', 'repair', migration, '--status', 'reverted', '--remote', '--yes'], options)
	assert.equal(repair.status, 0, `migration repair exited ${repair.status}:\n${repair.output}`)

	const pull = cli(['db', 'pull', '--remote', '--yes'], options)
	assert.equal(pull.status, 0, `db pull exited ${pull.status}:\n${pull.output}`)

	// The pushed migration is gone on purpose, so the pull must write a file
	// that recreates what the push applied: at least the notes table.
	const pulled = readdirSync(join(workdir, 'supabase', 'migrations'))
		.filter((name) => name.endsWith('.sql'))
		.map((name) => ({ name, version: name.split('_', 1)[0], sql: readFileSync(join(workdir, 'supabase', 'migrations', name), 'utf8') }))
	assert.equal(pulled.length, 1, `db pull wrote ${pulled.length} migration files: ${pulled.map((file) => file.name).join(', ')}`)
	const file = pulled[0]
	assert.ok(file !== undefined, 'db pull wrote no migration file')
	assert.ok(
		file.sql.includes(createNotes),
		`the pulled migration does not create the notes table:\n${file.sql}`,
	)
	assert.ok(file.version !== migration, 'the pulled version must differ from the pushed one, they are different entries')

	// The pull records what it wrote in the project's migration history: its
	// version is there and the pushed one is gone, reverted on purpose above.
	const history = cli(['migration', 'list', '--remote'], options)
	assert.equal(history.status, 0, `migration list exited ${history.status}:\n${history.output}`)
	const listed = lastJsonLine(history.output) as PullHistory
	const versions = new Set((listed.migrations ?? []).map((entry) => entry.remote))
	assert.ok(
		versions.has(file.version),
		`the pulled version ${file.version} is not in the project's migration history:\n${history.output}`,
	)
})
