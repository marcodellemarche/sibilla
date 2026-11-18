// The CLI applies the schema, sees it applied on a second run, and lists it.

import assert from 'node:assert/strict'
import test from 'node:test'
import { cli, lastJsonLine } from '../src/cli.ts'
import { suiteContext } from '../src/env.ts'

type PushOutput = { upToDate?: boolean; migrations?: string[]; message?: string }
type ListOutput = { migrations?: { local?: string; remote?: string }[] }

const migration = '20260101000000'

test('the CLI applies the migrations and a second push finds nothing to apply', () => {
	const { dbUrl } = suiteContext()

	const first = cli(['db', 'push', '--remote', dbUrl, '--yes'])
	assert.equal(first.status, 0, `db push exited ${first.status}:\n${first.output}`)
	const firstOutput = lastJsonLine(first.output) as PushOutput
	assert.equal(firstOutput.upToDate, false, `the first push did not apply anything:\n${first.output}`)
	assert.deepEqual(firstOutput.migrations, [`${migration}_notes.sql`], `the first push applied other migrations:\n${first.output}`)

	const second = cli(['db', 'push', '--remote', dbUrl, '--yes'])
	assert.equal(second.status, 0, `the second db push exited ${second.status}:\n${second.output}`)
	const secondOutput = lastJsonLine(second.output) as PushOutput
	assert.equal(secondOutput.upToDate, true, `the second push still had work to do:\n${second.output}`)
	assert.deepEqual(secondOutput.migrations, [], `the second push applied ${JSON.stringify(secondOutput.migrations)}`)
})

test('the CLI lists the migration as applied on the database', () => {
	const { dbUrl } = suiteContext()

	const result = cli(['migration', 'list', '--remote', dbUrl])
	assert.equal(result.status, 0, `migration list exited ${result.status}:\n${result.output}`)
	const listed = lastJsonLine(result.output) as ListOutput
	const row = (listed.migrations ?? []).find((entry) => entry.local === migration)
	assert.ok(row !== undefined, `migration list has no row for ${migration}:\n${result.output}`)
	assert.equal(row.remote, migration, `migration list shows ${migration} as not applied:\n${result.output}`)
})
