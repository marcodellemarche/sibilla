// A fresh project takes a few seconds before Realtime streams a change, so the
// suite waits for a probe row to arrive before it tests anything.

import type { SupabaseClient } from '@supabase/supabase-js'
import { randomUUID } from 'node:crypto'
import { sleep } from './clients.ts'

export type NoteRow = { id: number; owner: string; body: string }

export type Subscription = {
	received: NoteRow[]
	remove: () => Promise<void>
}

export async function subscribeToNotes(client: SupabaseClient, label: string, timeoutMs = 20000): Promise<Subscription> {
	const channel = client.channel(`e2e-${label}-${randomUUID().slice(0, 8)}`)
	const received: NoteRow[] = []
	const status = new Promise<string>((resolve) => {
		channel.on('postgres_changes', { event: 'INSERT', schema: 'public', table: 'notes' }, (payload) => {
			received.push(payload.new as NoteRow)
		})
		channel.subscribe((state) => {
			if (state === 'SUBSCRIBED' || state === 'CHANNEL_ERROR' || state === 'TIMED_OUT' || state === 'CLOSED') resolve(state)
		})
	})
	const outcome = await Promise.race([status, sleep(timeoutMs).then(() => 'TIMEOUT')])
	if (outcome !== 'SUBSCRIBED') throw new Error(`the Realtime channel of ${label} reported ${outcome}`)
	return {
		received,
		remove: async () => {
			await client.removeChannel(channel)
		},
	}
}

// Inserts probe rows until one arrives, then clears them: what the real test
// sees afterwards is only what the real test produced.
export async function waitForRealtime(
	client: SupabaseClient,
	subscription: Subscription,
	label: string,
	timeoutMs = 60000,
): Promise<number> {
	const deadline = Date.now() + timeoutMs
	let probes = 0
	while (subscription.received.length === 0) {
		if (Date.now() > deadline) {
			throw new Error(
				`Realtime did not deliver a change to ${label} within ${timeoutMs / 1000}s: ${probes} probe row(s) inserted, none arrived`,
			)
		}
		probes += 1
		const { error } = await client.from('notes').insert({ body: `realtime probe ${probes} ${randomUUID()}` })
		if (error !== null) throw new Error(`inserting a Realtime probe as ${label} failed: ${error.message}`)
		await sleep(1500)
	}
	subscription.received.length = 0
	return probes
}
