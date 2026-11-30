// The Site page's rules: the button each row earns, and what a rollback reads.

import assert from 'node:assert/strict'
import test from 'node:test'
import { ApiError, type Deploy, type Site } from './api.ts'
import {
	appShown,
	contentOf,
	deployRows,
	deployState,
	reasonLines,
	rollbackOutcome,
	serving,
	shortDigest,
	siteInterval,
	siteLimit,
	truncated,
	unconfirmedRollback,
} from './site.ts'

function aDeploy(number: number, live = false): Deploy {
	return {
		number,
		created_at: '2026-11-24T09:30:00Z',
		created_by: 'ada@example.com',
		files: 1,
		bytes: 1,
		live,
		kind: 'files',
		image: null,
		digest: null,
		port: null,
		memory_mib: null,
		state: 'ready',
		reason: '',
	}
}

function anImage(number: number, state: Deploy['state'], live = false, reason = ''): Deploy {
	return {
		...aDeploy(number, live),
		files: 0,
		bytes: 0,
		kind: 'image',
		image: 'ghcr.io/lantern/tidepool:1.4',
		digest: 'sha256:4f9a1c2be37d0a8e5f6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f',
		port: 3000,
		memory_mib: 512,
		state,
		reason,
	}
}

const aSite = (deploys: Deploy[], pending: number | null = null): Site => ({
	url: 'https://x',
	live: deploys.find((deploy) => deploy.live)?.number ?? null,
	pending,
	deploys,
})

const labels = (deploys: Deploy[], live: number | null): (string | null)[] =>
	deployRows(deploys, live).map((row) => row.label)

test('the deploy that is live has no button', () => {
	const deploys = [aDeploy(3), aDeploy(2, true), aDeploy(1)]
	assert.deepEqual(labels(deploys, 2), ['Make deploy 3 live', null, 'Roll back to deploy 1'])
})

test('below the live one is a way back, above it is the one to make live', () => {
	const deploys = [aDeploy(4), aDeploy(3), aDeploy(2, true), aDeploy(1)]
	assert.deepEqual(labels(deploys, 2), [
		'Make deploy 4 live',
		'Make deploy 3 live',
		null,
		'Roll back to deploy 1',
	])
})

test('with nothing live every row is the one to make live', () => {
	assert.deepEqual(labels([aDeploy(2), aDeploy(1)], null), ['Make deploy 2 live', 'Make deploy 1 live'])
})

test('a live deploy outside the listed ones leaves every row below it', () => {
	assert.deepEqual(labels([aDeploy(3), aDeploy(2)], 42), ['Roll back to deploy 3', 'Roll back to deploy 2'])
})

test('a deploy of one file reads one file, not one files', () => {
	assert.equal(contentOf(aDeploy(1)), '1 file, 1 B')
	assert.equal(contentOf({ ...aDeploy(2), files: 3, bytes: 2048 }), '3 files, 2 KiB')
})

test('a list of exactly the limit says only the newest are shown', () => {
	assert.equal(truncated([]), false)
	assert.equal(truncated([aDeploy(1)]), false)
	assert.equal(truncated(Array.from({ length: siteLimit - 1 }, (_, i) => aDeploy(i + 1))), false)
	assert.equal(truncated(Array.from({ length: siteLimit }, (_, i) => aDeploy(i + 1))), true)
})

test('a 2xx naming the deploy asked for is a confirmed rollback', () => {
	assert.deepEqual(rollbackOutcome(3, { deploy: aDeploy(3, true) }), { kind: 'confirmed', number: 3, pending: false })
})

test('a 2xx naming another deploy is not a confirmation', () => {
	assert.deepEqual(rollbackOutcome(3, { deploy: aDeploy(2, true) }), { kind: 'unconfirmed' })
})

test('a refusal is the API’s own message', () => {
	for (const status of [400, 404, 409]) {
		assert.deepEqual(rollbackOutcome(3, { error: new ApiError(status, 'deploy 3 does not exist') }), {
			kind: 'refused',
			message: 'deploy 3 does not exist',
		})
	}
})

test('a 5xx, no answer at all and a 3xx all leave the same doubt', () => {
	assert.deepEqual(rollbackOutcome(3, { error: new ApiError(502, 'the platform API is not reachable') }), {
		kind: 'unconfirmed',
	})
	assert.deepEqual(rollbackOutcome(3, { error: new ApiError(500, 'cannot roll back the site') }), { kind: 'unconfirmed' })
	assert.deepEqual(rollbackOutcome(3, { error: new ApiError(307, 'it answered a redirect') }), { kind: 'unconfirmed' })
	assert.deepEqual(rollbackOutcome(3, { error: new TypeError('fetch failed') }), { kind: 'unconfirmed' })
})

test('a 401 is a session that is over, not a refusal to show', () => {
	assert.deepEqual(rollbackOutcome(3, { error: new ApiError(401, 'this console has no session') }), {
		kind: 'signed-out',
	})
})

test('the unconfirmed sentence says it may have happened', () => {
	assert.match(unconfirmedRollback, /may have happened/)
	assert.match(unconfirmedRollback, /which deploy is live/)
})

test('a site whose live deploy is older than the listed ones is serving', () => {
	assert.equal(serving({ url: 'https://x', live: 3, pending: null, deploys: [] }), true)
	assert.equal(serving({ url: 'https://x', live: null, pending: null, deploys: [] }), false)
	assert.equal(serving(undefined), false)
})

test('a rollback answered with nothing is not a confirmation', () => {
	assert.deepEqual(rollbackOutcome(3, { deploy: null }), { kind: 'unconfirmed' })
})

test('an image on its way is confirmed as pending, not live', () => {
	assert.deepEqual(rollbackOutcome(4, { deploy: anImage(4, 'pending') }), { kind: 'confirmed', number: 4, pending: true })
})

test('an image deploy reads as its image, with a short digest', () => {
	assert.equal(contentOf(anImage(5, 'ready')), 'ghcr.io/lantern/tidepool:1.4')
	assert.equal(shortDigest(anImage(5, 'ready').digest), 'sha256:4f9a1c2be37d')
	assert.equal(shortDigest(null), null)
	assert.equal(shortDigest(''), null)
})

test('a row says live, pending, failed or kept', () => {
	assert.equal(deployState(anImage(5, 'ready', true)), 'LIVE')
	assert.equal(deployState(anImage(5, 'pending')), 'pending')
	assert.equal(deployState(anImage(5, 'failed', false, 'the image could not be pulled')), 'failed')
	assert.equal(deployState(aDeploy(4)), 'kept')
})

test('a pending image has no button, a failed one can be tried again', () => {
	const deploys = [anImage(6, 'pending'), anImage(5, 'failed'), aDeploy(4, true), anImage(3, 'ready')]
	assert.deepEqual(labels(deploys, 4), [null, 'Make deploy 5 live', null, 'Roll back to deploy 3'])
})

test('a crash reason is split from the last lines of the app', () => {
	assert.deepEqual(reasonLines('the app keeps crashing (exit code 1); its last lines:\nboom\nbye'), {
		summary: 'the app keeps crashing (exit code 1)',
		lines: 'boom\nbye',
	})
	assert.deepEqual(reasonLines('the image could not be pulled: not found'), { summary: 'the image could not be pulled: not found', lines: null })
})

test('the app is shown while an image is live, on its way, or the newest deploy', () => {
	assert.equal(appShown(aSite([aDeploy(2, true), anImage(1, 'ready')])), false)
	assert.equal(appShown(aSite([anImage(2, 'ready', true), aDeploy(1)])), true)
	assert.equal(appShown(aSite([anImage(3, 'pending'), aDeploy(2, true)], 3)), true)
	assert.equal(appShown(aSite([anImage(3, 'failed'), aDeploy(2, true)])), true)
	assert.equal(appShown(aSite([anImage(3, 'ready'), aDeploy(2, true)])), false)
	assert.equal(appShown(aSite([])), false)
})

test('the deploys are read every 5 s while an image is on its way', () => {
	assert.equal(siteInterval(aSite([anImage(3, 'pending')], 3)), 5000)
	assert.equal(siteInterval(aSite([aDeploy(2, true)])), 30000)
	assert.equal(siteInterval(undefined), 30000)
})
