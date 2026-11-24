// A path segment is a project's ref or it is not: only the second shape reaches
// the API.

import assert from 'node:assert/strict'
import test from 'node:test'
import { isARef } from './ref.ts'

test('a ref is 20 lower case letters and digits', () => {
	assert.equal(isARef('kxwqnbrmtzvphlgdacfe'), true)
	assert.equal(isARef('01234567890123456789'), true)
})

test('anything else is not one', () => {
	for (const segment of ['', 'kxwqnbrmtzvphlgdacf', 'kxwqnbrmtzvphlgdacfee', 'KXWQNBRMTZVPHLGDACFE', 'kxwqnbrmtzvphlgdacf-', 'notaref', '../etc', 'kxwqnbrmtzvphlgdacf%20']) {
		assert.equal(isARef(segment), false, `${segment} was taken for a ref`)
	}
})
