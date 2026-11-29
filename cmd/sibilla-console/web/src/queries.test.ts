// What a page asks the platform: the interval of a project that is not there is
// none, and the rest follow the status.

import assert from 'node:assert/strict'
import test from 'node:test'
import { ApiError } from './api.ts'
import { MOVING_INTERVAL, RESTING_INTERVAL } from './poll.ts'
import { QueryClient } from '@tanstack/react-query'
import { forgetBackend, listedProject, missing, pollUntil, present } from './queries.ts'

test('a project that is not there is asked about no more', () => {
	assert.equal(pollUntil({ state: { error: new ApiError(404, 'project not found') } }), false)
	// The one that was there when the page opened, too.
	assert.equal(
		pollUntil({ state: { data: { status: 'GOING_DOWN' }, error: new ApiError(404, 'project not found') } }),
		false,
	)
})

test('a first failure that is not a 404 keeps asking, at the moving interval', () => {
	assert.equal(pollUntil({ state: { error: new ApiError(502, 'the platform is not reachable') } }), MOVING_INTERVAL)
	assert.equal(pollUntil({ state: { error: new Error('the network is down') } }), MOVING_INTERVAL)
	assert.equal(pollUntil({ state: {} }), MOVING_INTERVAL)
})

test('a project on its way is asked about every 3 seconds, a resting one every 30', () => {
	assert.equal(pollUntil({ state: { data: { status: 'COMING_UP' } } }), MOVING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'UPGRADING' } } }), MOVING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'ACTIVE_HEALTHY' } } }), RESTING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'INIT_FAILED' } } }), RESTING_INTERVAL)
})

test('a poll that failed keeps its project and the resting interval', () => {
	assert.equal(
		pollUntil({ state: { data: { status: 'ACTIVE_HEALTHY' }, error: new ApiError(502, 'no answer') } }),
		RESTING_INTERVAL,
	)
})

test('a deleted project is asked about no more', () => {
	assert.equal(pollUntil({ state: { data: { status: 'GOING_DOWN' } } }), false)
	assert.equal(pollUntil({ state: { data: { status: 'REMOVED' } } }), false)
})

test('a page has no project when it is not there or deleted', () => {
	assert.equal(missing({ error: new ApiError(404, 'project not found') }), true)
	assert.equal(missing({ data: { status: 'GOING_DOWN' } }), true)
	assert.equal(missing({ data: { status: 'REMOVED' } }), true)
	// A poll that failed keeps the project it had.
	assert.equal(missing({ data: { status: 'ACTIVE_HEALTHY' }, error: new ApiError(502, 'no answer') }), false)
	assert.equal(missing({ error: new ApiError(502, 'no answer') }), false)
	assert.equal(missing({ data: { status: 'COMING_UP' } }), false)
})

test('the list leaves out the projects that are deleted', () => {
	const one = (ref: string, status: string) => ({ ref, name: ref, status, organization_slug: 'org' })
	const listed = [
		one('healthy', 'ACTIVE_HEALTHY'),
		one('going', 'GOING_DOWN'),
		one('coming', 'COMING_UP'),
		one('removed', 'REMOVED'),
		one('failed', 'INIT_FAILED'),
	]
	assert.deepEqual(
		present(listed).map((project) => project.ref),
		['healthy', 'coming', 'failed'],
	)
	assert.deepEqual(present([]), [])
})

test('a project the list knows is shown from the list until its own read is in', () => {
	const one = (ref: string, name: string) => ({ ref, name, status: 'ACTIVE_HEALTHY', organization_slug: 'org' })
	const listed = [one('aaaaaaaaaaaaaaaaaaaa', 'notes'), one('bbbbbbbbbbbbbbbbbbbb', 'tasks')]
	assert.equal(listedProject(listed, 'bbbbbbbbbbbbbbbbbbbb')?.name, 'tasks')
	assert.equal(listedProject(listed, 'cccccccccccccccccccc'), undefined)
	assert.equal(listedProject(undefined, 'aaaaaaaaaaaaaaaaaaaa'), undefined)
})

test('a project with no backend rests, and one losing it keeps moving', () => {
	assert.equal(pollUntil({ state: { data: { status: 'INACTIVE' } } }), RESTING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'PAUSING' } } }), MOVING_INTERVAL)
})

test('what was read of a backend is forgotten, and the site and the project are kept', () => {
	const client = new QueryClient()
	const ref = 'kxwqnbrmtzvphlgdacfe'
	for (const name of ['keys', 'auth-config', 'secrets', 'functions', 'backups', 'site', 'project']) {
		client.setQueryData([name, ref], { read: name })
	}
	client.setQueryData(['keys', 'pmvbcrkztlqshdawgxfe'], { read: 'another project' })
	client.setQueryData(['studio', ref, 'database', 0], 'studio/address')
	forgetBackend(client, ref)
	for (const name of ['keys', 'auth-config', 'secrets', 'functions', 'backups']) {
		assert.equal(client.getQueryData([name, ref]), undefined, `${name} is still there`)
	}
	assert.equal(client.getQueryData(['studio', ref, 'database', 0]), undefined)
	assert.deepEqual(client.getQueryData(['site', ref]), { read: 'site' })
	assert.deepEqual(client.getQueryData(['project', ref]), { read: 'project' })
	assert.deepEqual(client.getQueryData(['keys', 'pmvbcrkztlqshdawgxfe']), { read: 'another project' })
})
