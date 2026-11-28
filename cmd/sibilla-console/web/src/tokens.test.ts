// The access tokens page's rules: the state of a token and the expiries the
// dialog offers.

import assert from 'node:assert/strict'
import test from 'node:test'
import type { AccessToken } from './api.ts'
import { expiries, retired, tokenState } from './tokens.ts'

const now = new Date('2026-11-24T12:00:00Z')

function aToken(fields: Partial<AccessToken> = {}): AccessToken {
	return {
		id: '00000000-0000-4000-8000-000000000000',
		name: 'laptop',
		created_at: '2026-11-24T09:00:00Z',
		last_used_at: null,
		expires_at: null,
		revoked_at: null,
		...fields,
	}
}

test('a token with no expiry and no revoke is valid', () => {
	assert.equal(tokenState(aToken(), now), 'valid')
})

test('a token that has expired says so', () => {
	assert.equal(tokenState(aToken({ expires_at: '2026-11-24T11:59:00Z' }), now), 'expired')
	assert.equal(tokenState(aToken({ expires_at: '2026-11-24T12:00:00Z' }), now), 'expired')
	assert.equal(tokenState(aToken({ expires_at: '2026-11-24T12:01:00Z' }), now), 'valid')
})

test('a revoked token is revoked, whatever its expiry says', () => {
	assert.equal(tokenState(aToken({ revoked_at: '2026-11-24T10:00:00Z' }), now), 'revoked')
	assert.equal(
		tokenState(aToken({ revoked_at: '2026-11-24T10:00:00Z', expires_at: '2026-11-24T11:00:00Z' }), now),
		'revoked',
	)
})

test('the three expiries are the API’s own hours', () => {
	assert.deepEqual(
		expiries.map((expiry) => [expiry.label, expiry.hours]),
		[
			['Never', 0],
			['30 days', 720],
			['90 days', 2160],
		],
	)
})

test('the revoked and the expired tokens are the retired ones', () => {
	const list = [
		aToken({ id: 'valid' }),
		aToken({ id: 'expired', expires_at: '2026-11-24T11:00:00Z' }),
		aToken({ id: 'revoked', revoked_at: '2026-11-24T10:00:00Z' }),
		aToken({ id: 'later', expires_at: '2026-12-24T11:00:00Z' }),
	]
	assert.deepEqual(
		retired(list, now).map((one) => one.id),
		['expired', 'revoked'],
	)
})
