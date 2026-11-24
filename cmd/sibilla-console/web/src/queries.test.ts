// What a page asks the platform: the interval of a project that is not there is
// none, and the rest follow the status.

import assert from 'node:assert/strict'
import test from 'node:test'
import { ApiError } from './api.ts'
import { MOVING_INTERVAL, RESTING_INTERVAL } from './poll.ts'
import { pollUntil } from './queries.ts'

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
	assert.equal(pollUntil({ state: { data: { status: 'GOING_DOWN' } } }), MOVING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'ACTIVE_HEALTHY' } } }), RESTING_INTERVAL)
	assert.equal(pollUntil({ state: { data: { status: 'INIT_FAILED' } } }), RESTING_INTERVAL)
})

test('a poll that failed keeps its project and the resting interval', () => {
	assert.equal(
		pollUntil({ state: { data: { status: 'ACTIVE_HEALTHY' }, error: new ApiError(502, 'no answer') } }),
		RESTING_INTERVAL,
	)
})
