// Relative times and sizes, from a clock the test gives.

import assert from 'node:assert/strict'
import test from 'node:test'
import { formatSize, relativeTime, utcTime } from './format.ts'

const now = new Date('2026-11-24T12:00:00Z')

test('a time a few seconds back reads as just now', () => {
	assert.equal(relativeTime('2026-11-24T11:59:50Z', now), 'just now')
	assert.equal(relativeTime('2026-11-24T11:59:20Z', now), 'just now')
})

test('minutes, hours, days and years say how many', () => {
	assert.equal(relativeTime('2026-11-24T11:42:00Z', now), '18 minutes ago')
	assert.equal(relativeTime('2026-11-24T11:59:00Z', now), '1 minute ago')
	assert.equal(relativeTime('2026-11-24T10:00:00Z', now), '2 hours ago')
	assert.equal(relativeTime('2026-11-24T11:00:00Z', now), '1 hour ago')
	assert.equal(relativeTime('2026-11-21T12:00:00Z', now), '3 days ago')
	assert.equal(relativeTime('2026-11-23T12:00:00Z', now), '1 day ago')
	assert.equal(relativeTime('2026-08-24T12:00:00Z', now), '3 months ago')
	assert.equal(relativeTime('2024-11-24T12:00:00Z', now), '2 years ago')
})

test('a time in the future is not a negative count', () => {
	assert.equal(relativeTime('2026-11-24T12:05:00Z', now), 'just now')
})

test('a time that is not one says unknown', () => {
	assert.equal(relativeTime('not a time', now), 'unknown')
	assert.equal(utcTime('not a time'), 'unknown')
})

test('a time is printed in UTC and says so', () => {
	assert.equal(utcTime('2026-11-24T09:30:00+01:00'), '2026-11-24 08:30 UTC')
})

test('sizes are in B, KiB and MiB with one decimal at most', () => {
	assert.equal(formatSize(0), '0 B')
	assert.equal(formatSize(1023), '1023 B')
	assert.equal(formatSize(1024), '1 KiB')
	assert.equal(formatSize(1536), '1.5 KiB')
	assert.equal(formatSize(1024 * 1024 - 1), '1024 KiB')
	assert.equal(formatSize(1024 * 1024), '1 MiB')
	assert.equal(formatSize(2.1 * 1024 * 1024), '2.1 MiB')
	assert.equal(formatSize(12 * 1024 * 1024), '12 MiB')
})
