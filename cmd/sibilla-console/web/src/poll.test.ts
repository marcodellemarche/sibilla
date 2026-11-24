// The polling interval: 3 seconds while a project is moving, 30 while it is
// not, and nothing at all while the tab is hidden.

import assert from 'node:assert/strict'
import test from 'node:test'
import { MOVING_INTERVAL, RESTING_INTERVAL, pollInterval } from './poll.ts'

test('a project on its way is asked about every 3 seconds', () => {
	assert.equal(pollInterval('COMING_UP', false), MOVING_INTERVAL)
	assert.equal(pollInterval('UPGRADING', false), MOVING_INTERVAL)
	assert.equal(pollInterval('GOING_DOWN', false), MOVING_INTERVAL)
	assert.equal(MOVING_INTERVAL, 3000)
})

test('a project that has stopped is asked about every 30 seconds', () => {
	assert.equal(pollInterval('ACTIVE_HEALTHY', false), RESTING_INTERVAL)
	assert.equal(pollInterval('INIT_FAILED', false), RESTING_INTERVAL)
	assert.equal(RESTING_INTERVAL, 30000)
})

test('a hidden tab is asked about not at all', () => {
	for (const status of ['COMING_UP', 'ACTIVE_HEALTHY', 'INIT_FAILED']) {
		assert.equal(pollInterval(status, true), false, `${status} keeps polling in a hidden tab`)
	}
})
