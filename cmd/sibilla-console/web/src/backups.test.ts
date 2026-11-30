// The overview's backup card, from answers the API gives.

import assert from 'node:assert/strict'
import test from 'node:test'
import type { Backups } from './api.ts'
import { backupSetting, backupSummary } from './backups.ts'

const now = new Date('2026-11-28T12:00:00Z')

function report(state: string, problems: string[] = [], spooled = 0): Backups {
	return {
		enabled: true,
		reachable: true,
		status: {
			state,
			problems,
			window_from: '2026-11-20T03:00:00Z',
			window_to: '2026-11-28T11:59:10Z',
			wal: { closed_at: '2026-11-28T11:59:10Z', spooled },
			base_backups: { newest_at: '2026-11-28T03:00:00Z', newest_key: '0123456789ABCDEF012345670123456789ABCDEF' },
		},
	}
}

test('backups off say so and nothing else', () => {
	assert.deepEqual(backupSummary({ enabled: false, reachable: false }, now), {
		kind: 'info',
		headline: 'Backups are off on this platform.',
		problems: [],
		facts: [],
	})
})

test('a working project shows when WAL and the base backup reached S3, and the window', () => {
	const summary = backupSummary(report('ok'), now)
	assert.equal(summary.kind, 'success')
	assert.deepEqual(summary.facts, [
		['Newest WAL on S3', '1 minute ago'],
		['Newest base backup', '9 hours ago'],
		['Base backup key', '0123 4567 89AB CDEF'],
		['Restore window', '2026-11-20 03:00 UTC to 2026-11-28 11:59 UTC'],
	])
})

test('a base backup made before its key was recorded says so, and no base backup shows no key', () => {
	const old = report('ok')
	if (old.status !== undefined) delete old.status.base_backups.newest_key
	assert.deepEqual(backupSummary(old, now).facts[2], ['Base backup key', 'not recorded'])
	const none = report('starting')
	if (none.status !== undefined) none.status.base_backups = { newest_at: null }
	assert.ok(!backupSummary(none, now).facts.some(([label]) => label === 'Base backup key'))
})

test('a failing project lists its problems and the backlog', () => {
	const summary = backupSummary(report('failing', ['pushing WAL to S3 fails since 2026-11-28T11:50:00Z: timeout'], 7), now)
	assert.equal(summary.kind, 'danger')
	assert.deepEqual(summary.problems, ['pushing WAL to S3 fails since 2026-11-28T11:50:00Z: timeout'])
	assert.deepEqual(summary.facts.at(-1), ['Waiting to upload', '7 WAL segments'])
})

test('a sidecar that does not answer is a failure', () => {
	const summary = backupSummary({ enabled: true, reachable: false, problem: 'the backup sidecar does not answer' }, now)
	assert.equal(summary.kind, 'danger')
	assert.equal(summary.headline, 'Backups are not working: the backup sidecar does not answer.')
})

test('the Storage files show their newest manifest, and their failures fail the card', () => {
	const working = report('ok')
	working.files = { reachable: true, status: { state: 'ok', problems: null, manifest_at: '2026-11-28T11:58:00Z', files: 12 } }
	const summary = backupSummary(working, now)
	assert.equal(summary.kind, 'success')
	assert.deepEqual(summary.facts.at(-1), ['Storage files', '12 files, manifest 2 minutes ago'])

	const failing = report('ok')
	failing.files = {
		reachable: true,
		status: { state: 'failing', problems: ['backing up the Storage files fails since 2026-11-28T11:50:00Z: timeout'], manifest_at: null, files: 0 },
	}
	assert.deepEqual(backupSummary(failing, now).problems, ['backing up the Storage files fails since 2026-11-28T11:50:00Z: timeout'])
	assert.equal(backupSummary(failing, now).kind, 'danger')

	const away = report('ok')
	away.files = { reachable: false, problem: 'the Storage pod is not running' }
	assert.deepEqual(backupSummary(away, now).problems, ['Storage files: the Storage pod is not running'])

	const starting = report('ok')
	starting.files = { reachable: true, status: { state: 'starting', problems: null, manifest_at: null, files: 0 } }
	assert.equal(backupSummary(starting, now).kind, 'info')
	assert.deepEqual(backupSummary(starting, now).facts.at(-1), ['Storage files', 'not yet'])
})

test('the settings page says backups are off, and what that costs', () => {
	assert.deepEqual(backupSetting({ enabled: false, reachable: false }), {
		value: 'Off',
		warning: 'This platform keeps no backups: a lost disk loses this project.',
	})
	assert.deepEqual(backupSetting(report('ok')), { value: 'On', warning: null })
})
