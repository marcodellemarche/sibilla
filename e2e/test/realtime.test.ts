// Realtime: a user subscribed to postgres_changes on notes receives its own
// insert, and the other user's subscription does not receive it.

import assert from 'node:assert/strict'
import test from 'node:test'
import { randomUUID } from 'node:crypto'
import { sleep, signInWithMagicLink } from '../src/clients.ts'
import { subscribeToNotes, waitForRealtime } from '../src/realtime.ts'

// Proving that a subscription receives nothing means waiting: the row could
// always arrive a moment later.
const silenceMs = 15000

test('a user receives its own insert and the other user does not', async () => {
	const first = await signInWithMagicLink('realtime-a')
	const second = await signInWithMagicLink('realtime-b')

	const firstSubscription = await subscribeToNotes(first.client, 'a')
	const secondSubscription = await subscribeToNotes(second.client, 'b')
	try {
		await waitForRealtime(first.client, firstSubscription, first.email)
		await waitForRealtime(second.client, secondSubscription, second.email)

		const body = `realtime note ${randomUUID()}`
		const inserted = await first.client.from('notes').insert({ body })
		assert.equal(inserted.error, null, `inserting the note failed: ${inserted.error?.message}`)

		const ownDeadline = Date.now() + silenceMs
		while (Date.now() < ownDeadline && !firstSubscription.received.some((row) => row.body === body)) {
			await sleep(500)
		}

		const received = firstSubscription.received.map((row) => row.body)
		assert.ok(
			received.includes(body),
			`the subscriber did not receive its own insert within ${silenceMs / 1000}s: it received ${JSON.stringify(received)}`,
		)

		// The same silence after the insert arrived, so a leak has time to show up.
		await sleep(silenceMs)

		const leaked = secondSubscription.received.filter((row) => row.owner === first.id)
		assert.deepEqual(
			leaked.map((row) => row.body),
			[],
			`the other user's subscription received ${JSON.stringify(leaked.map((row) => row.body))}, owned by ${first.email}`,
		)
	} finally {
		await firstSubscription.remove()
		await secondSubscription.remove()
	}
})
