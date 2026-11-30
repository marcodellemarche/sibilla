// The status words, the dot colors and the questions a page asks about a
// status. Run by `node --test`: no DOM, no build.

import assert from 'node:assert/strict'
import test from 'node:test'
import { backendAway, deleted, healthy, removable, resting, siteOnly, siteOpen, statusKind, statusWord } from './status.ts'

test('every status the API answers has the word the design system lists', () => {
	assert.equal(statusWord('ACTIVE_HEALTHY'), 'healthy')
	assert.equal(statusWord('COMING_UP'), 'coming up')
	assert.equal(statusWord('UPGRADING'), 'upgrading')
	assert.equal(statusWord('GOING_DOWN'), 'going down')
	assert.equal(statusWord('INIT_FAILED'), 'failed')
	assert.equal(statusWord('REMOVED'), 'removed')
	assert.equal(statusWord('INACTIVE'), 'site only')
	assert.equal(statusWord('PAUSING'), 'removing backend')
	assert.equal(statusWord('RESTORING'), 'waiting for restore')
})

test('a status we have no word for is not made up', () => {
	assert.equal(statusWord('SOMETHING_ELSE'), 'something_else')
})

test('every status has the class of its dot', () => {
	assert.equal(statusKind('ACTIVE_HEALTHY'), 'healthy')
	assert.equal(statusKind('COMING_UP'), 'coming-up')
	assert.equal(statusKind('UPGRADING'), 'upgrading')
	assert(statusKind('GOING_DOWN') === 'going-down')
	assert.equal(statusKind('INIT_FAILED'), 'failed')
	assert.equal(statusKind('REMOVED'), 'removed')
	assert.equal(statusKind('INACTIVE'), 'site-only')
	assert.equal(statusKind('PAUSING'), 'removing-backend')
	assert.equal(statusKind('RESTORING'), 'waiting-for-restore')
	assert.equal(statusKind('pending'), 'pending')
	assert.equal(statusWord('pending'), 'pending')
	// A status we do not know is drawn as what is gone, not as what works.
	assert.equal(statusKind('SOMETHING_ELSE'), 'removed')
})

test('only a status that has stopped moving is resting', () => {
	assert.equal(resting('ACTIVE_HEALTHY'), true)
	assert.equal(resting('INIT_FAILED'), true)
	assert.equal(resting('REMOVED'), true)
	assert.equal(resting('INACTIVE'), true)
	// Only a restore someone runs moves it.
	assert.equal(resting('RESTORING'), true)
	for (const moving of ['COMING_UP', 'UPGRADING', 'GOING_DOWN', 'PAUSING']) {
		assert.equal(resting(moving), false, `${moving} is not resting`)
	}
})

test('only a healthy project can be used', () => {
	assert.equal(healthy('ACTIVE_HEALTHY'), true)
	for (const other of ['COMING_UP', 'INIT_FAILED', 'UPGRADING', 'GOING_DOWN', 'REMOVED', 'INACTIVE', 'PAUSING']) {
		assert.equal(healthy(other), false, `${other} is not healthy`)
	}
})

test('a project going down or removed is a deleted one', () => {
	assert.equal(deleted('GOING_DOWN'), true)
	assert.equal(deleted('REMOVED'), true)
	for (const other of ['ACTIVE_HEALTHY', 'COMING_UP', 'UPGRADING', 'INIT_FAILED']) {
		assert.equal(deleted(other), false, `${other} is not deleted`)
	}
})

test('a project with no backend is site only, and one losing it or waiting for it is apart', () => {
	assert.equal(siteOnly('INACTIVE'), true)
	assert.equal(backendAway('PAUSING'), true)
	assert.equal(backendAway('RESTORING'), true)
	for (const other of ['ACTIVE_HEALTHY', 'COMING_UP', 'UPGRADING', 'INIT_FAILED', 'PAUSING', 'RESTORING', 'GOING_DOWN']) {
		assert.equal(siteOnly(other), false, `${other} is not site only`)
	}
	for (const other of ['ACTIVE_HEALTHY', 'COMING_UP', 'INACTIVE']) {
		assert.equal(backendAway(other), false, `${other} is not losing its backend`)
	}
})

test('the site is there in every status of a project that is there', () => {
	for (const open of ['ACTIVE_HEALTHY', 'COMING_UP', 'UPGRADING', 'INIT_FAILED', 'INACTIVE', 'PAUSING', 'RESTORING']) {
		assert.equal(siteOpen(open), true, `${open} has no site`)
	}
	for (const shut of ['', 'GOING_DOWN', 'REMOVED']) {
		assert.equal(siteOpen(shut), false, `${shut} has a site`)
	}
})

test('a backend can be removed when it is there and not upgrading', () => {
	for (const yes of ['ACTIVE_HEALTHY', 'COMING_UP', 'INIT_FAILED']) {
		assert.equal(removable(yes), true, `${yes} cannot lose its backend`)
	}
	for (const no of ['UPGRADING', 'INACTIVE', 'PAUSING', 'RESTORING', 'GOING_DOWN', 'REMOVED']) {
		assert.equal(removable(no), false, `${no} can lose its backend`)
	}
})
