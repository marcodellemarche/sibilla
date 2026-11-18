// REST with row-level security: a user writes a note and reads back only its
// own, and a client with the publishable key alone reads none.

import assert from 'node:assert/strict'
import test from 'node:test'
import { randomUUID } from 'node:crypto'
import { newClient, signInWithMagicLink } from '../src/clients.ts'

test('each user reads back only its own notes', async () => {
	const first = await signInWithMagicLink('rest-a')
	const second = await signInWithMagicLink('rest-b')

	const bodyFirst = `note of the first user ${randomUUID()}`
	const insertedFirst = await first.client.from('notes').insert({ body: bodyFirst }).select().single()
	assert.equal(insertedFirst.error, null, `inserting the first note failed: ${insertedFirst.error?.message}`)
	assert.equal(insertedFirst.data?.owner, first.id, 'the inserted note is not owned by the user that wrote it')

	const bodySecond = `note of the second user ${randomUUID()}`
	const insertedSecond = await second.client.from('notes').insert({ body: bodySecond }).select().single()
	assert.equal(insertedSecond.error, null, `inserting the second note failed: ${insertedSecond.error?.message}`)

	const readFirst = await first.client.from('notes').select('id, owner, body')
	assert.equal(readFirst.error, null, `reading the notes failed: ${readFirst.error?.message}`)
	const rowsFirst = readFirst.data ?? []

	const foreign = rowsFirst.filter((row) => row.owner !== first.id)
	assert.deepEqual(
		foreign.map((row) => row.body),
		[],
		`a user saw another user's note: ${first.email} read ${foreign.length} row(s) owned by someone else, bodies ${JSON.stringify(foreign.map((row) => row.body))}`,
	)
	assert.ok(
		rowsFirst.some((row) => row.body === bodyFirst),
		`the first user cannot read back its own note; it saw ${JSON.stringify(rowsFirst.map((row) => row.body))}`,
	)
	assert.ok(
		!rowsFirst.some((row) => row.body === bodySecond),
		`the first user can read the second user's note ${bodySecond}`,
	)

	const readSecond = await second.client.from('notes').select('id, owner, body')
	assert.equal(readSecond.error, null, `reading the notes as the second user failed: ${readSecond.error?.message}`)
	const rowsSecond = readSecond.data ?? []
	const foreignSecond = rowsSecond.filter((row) => row.owner !== second.id)
	assert.deepEqual(
		foreignSecond.map((row) => row.body),
		[],
		`a user saw another user's note: ${second.email} read ${foreignSecond.length} row(s) owned by someone else, bodies ${JSON.stringify(foreignSecond.map((row) => row.body))}`,
	)
	assert.ok(
		rowsSecond.some((row) => row.body === bodySecond),
		`the second user cannot read back its own note; it saw ${JSON.stringify(rowsSecond.map((row) => row.body))}`,
	)
})

test('a client with only the publishable key reads no notes', async () => {
	const anonymous = newClient()

	const { data, error } = await anonymous.from('notes').select('id, owner, body')
	assert.equal(error, null, `the anonymous select failed instead of returning nothing: ${error?.message}`)
	assert.deepEqual(data ?? [], [], `the publishable key alone read ${(data ?? []).length} note(s)`)
})
