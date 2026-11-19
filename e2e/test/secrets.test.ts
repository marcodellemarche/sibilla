// The two routes the CLI reads without touching the database: the project's
// secrets and its TypeScript types.

import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { cpSync, mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'

type SecretRow = { name?: string; value?: string; updated_at?: string }

const secretName = 'SIBILLA_E2E_SECRET'
const secretValue = 'a-value-the-digest-hides'

function digest(value: string): string {
	return `sha256:${createHash('sha256').update(value).digest('hex')}`
}

// A linked project in a throwaway copy of e2e/supabase, with no database
// password anywhere: `secrets` and `gen types` never need one.
function linkedProject(): { workdir: string; profile: string; token: string } {
	const { projectRef, platformToken, cliProfile } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-secrets-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	const linked = cli(['link', '--project-ref', projectRef], {
		profile: cliProfile,
		token: platformToken,
		workdir,
	})
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	return { workdir, profile: cliProfile, token: platformToken }
}

test('the CLI sets, lists and unsets secrets', () => {
	const { workdir, profile, token } = linkedProject()
	const options = { workdir, profile, token }

	// The CLI refuses a SUPABASE_ name itself and never sends it, so the value
	// below is the one the server has to keep out of the list.
	const set = cli(['secrets', 'set', `${secretName}=${secretValue}`, '--yes'], options)
	assert.equal(set.status, 0, `secrets set exited ${set.status}:\n${set.output}`)

	const list = cli(['secrets', 'list'], options)
	assert.equal(list.status, 0, `secrets list exited ${list.status}:\n${list.output}`)
	assert.ok(list.output.includes(secretName), `secrets list does not show ${secretName}:\n${list.output}`)
	assert.ok(
		list.output.includes(digest(secretValue)),
		`secrets list does not show the digest of ${secretName}:\n${list.output}`,
	)
	assert.ok(
		!list.output.includes(secretValue),
		`secrets list shows the value of ${secretName}:\n${list.output}`,
	)

	const unset = cli(['secrets', 'unset', secretName, '--yes'], options)
	assert.equal(unset.status, 0, `secrets unset exited ${unset.status}:\n${unset.output}`)

	const after = cli(['secrets', 'list'], options)
	assert.equal(after.status, 0, `secrets list exited ${after.status}:\n${after.output}`)
	assert.ok(!after.output.includes(secretName), `secrets list still shows ${secretName}:\n${after.output}`)
})

test('the CLI generates types for the linked project', () => {
	const { workdir, profile, token } = linkedProject()

	// No password and no rest-version file: the CLI asks the Management API,
	// which forwards to the project's own postgres-meta.
	const result = cli(['gen', 'types', 'typescript', '--linked'], { workdir, profile, token })
	assert.equal(result.status, 0, `gen types exited ${result.status}:\n${result.output}`)
	assert.ok(
		result.output.includes('notes'),
		`the types have no notes table, which the migrations create:\n${result.output}`,
	)
	assert.ok(
		result.output.includes('Database'),
		`the output is not a generated Database type:\n${result.output}`,
	)
})
