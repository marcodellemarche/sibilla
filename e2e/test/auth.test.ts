// Two new users sign up with a magic link: the mail reaches each of them in
// Mailpit, the link gives a session, and auth.getUser() returns the address.

import assert from 'node:assert/strict'
import test from 'node:test'
import { signInWithMagicLink } from '../src/clients.ts'

test('two new users sign in with a magic link caught in Mailpit', async () => {
	const first = await signInWithMagicLink('auth-a')
	const second = await signInWithMagicLink('auth-b')

	assert.notEqual(first.id, second.id, `both users got the same id ${first.id}`)

	const { data, error } = await first.client.auth.getUser()
	assert.equal(error, null, `auth.getUser() failed: ${error?.message}`)
	assert.equal(data.user?.email, first.email)
	assert.equal(data.user?.id, first.id)

	const { data: other, error: otherError } = await second.client.auth.getUser()
	assert.equal(otherError, null, `auth.getUser() failed for the second user: ${otherError?.message}`)
	assert.equal(other.user?.email, second.email)
})
