// The CLI applies the schema and lists it against the linked project through the
// platform's 5432 router. A bare --remote is the linked project; no URL is
// passed anywhere.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli, lastJsonLine } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'

type PushOutput = { upToDate?: boolean; migrations?: string[]; message?: string }
type ListOutput = { migrations?: { local?: string; remote?: string }[] }

const migration = '20260101000000'

// The CLI reads the database password from the environment, the way a user's
// shell would.
function dbEnv(password: string): NodeJS.ProcessEnv {
	return { ...process.env, SUPABASE_DB_PASSWORD: password }
}

// A linked project in a throwaway copy of e2e/supabase: link writes
// supabase/.temp, which must never land in the repository.
function linkedProject(): { workdir: string; password: string; profile: string; token: string } {
	const { projectRef, platformToken, cliProfile, dbPassword } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-push-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })

	const linked = cli(['link', '--project-ref', projectRef], {
		profile: cliProfile,
		token: platformToken,
		workdir,
	})
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	assert.equal(readdirSync(join(workdir, 'supabase')).includes('.temp'), true, 'link wrote no supabase/.temp')

	return { workdir, password: dbPassword, profile: cliProfile, token: platformToken }
}

test('the CLI applies the migrations and a second push finds nothing to apply', () => {
	const { workdir, password, profile, token } = linkedProject()
	const options = { workdir, profile, token, env: dbEnv(password) }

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
	const { workdir, password, profile, token } = linkedProject()

	const result = cli(['migration', 'list', '--remote'], { workdir, profile, token, env: dbEnv(password) })
	assert.equal(result.status, 0, `migration list exited ${result.status}:\n${result.output}`)
	const listed = lastJsonLine(result.output) as ListOutput
	const row = (listed.migrations ?? []).find((entry) => entry.local === migration)
	assert.ok(row !== undefined, `migration list has no row for ${migration}:\n${result.output}`)
	assert.equal(row.remote, migration, `migration list shows ${migration} as not applied:\n${result.output}`)
})
