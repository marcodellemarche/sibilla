// The pieces every test shares: a signed-in user with its own client, and the
// magic link that got it there, caught in Mailpit.

import { createClient, type SupabaseClient } from '@supabase/supabase-js'
import { randomUUID } from 'node:crypto'
import { suiteContext } from './env.ts'
import { target } from './target.ts'

export const bucket = 'notes-files'

export function newClient(): SupabaseClient {
	const { projectUrl, publishableKey } = suiteContext()
	return createClient(projectUrl, publishableKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
}

export function sleep(ms: number): Promise<void> {
	return new Promise((resolve) => setTimeout(resolve, ms))
}

type MailpitMessage = { ID: string; To?: { Address: string }[] }

type MailpitMessageBody = { HTML?: string; Text?: string }

export type Mail = { id: string; link: string }

async function messages(): Promise<MailpitMessage[]> {
	const response = await fetch(`${target().mailpitApi}/messages`)
	if (!response.ok) throw new Error(`Mailpit answered ${response.status} on /messages`)
	const body = (await response.json()) as { messages?: MailpitMessage[] }
	return body.messages ?? []
}

// Waits for the mail to reach a recipient, then pulls the magic link out of it.
// The address is unique per test, so no earlier mail can be mistaken for it.
export async function waitForMagicLink(address: string, timeoutMs = 30000): Promise<Mail> {
	const deadline = Date.now() + timeoutMs
	let seen: string[] = []
	while (Date.now() < deadline) {
		const all = await messages()
		seen = all.map((message) => message.To?.[0]?.Address ?? '?')
		const found = all.find((message) => message.To?.[0]?.Address === address)
		if (found !== undefined) {
			const response = await fetch(`${target().mailpitApi}/message/${found.ID}`)
			if (!response.ok) throw new Error(`Mailpit answered ${response.status} on /message/${found.ID}`)
			const body = (await response.json()) as MailpitMessageBody
			const html = body.HTML ?? ''
			const match = /href="([^"]+)"/.exec(html)
			if (match?.[1] === undefined) {
				throw new Error(`the mail to ${address} has no link in it: ${(body.Text ?? html).slice(0, 200)}`)
			}
			return { id: found.ID, link: match[1].replaceAll('&amp;', '&') }
		}
		await sleep(500)
	}
	throw new Error(`no mail to ${address} in Mailpit within ${timeoutMs / 1000}s; recipients seen: ${seen.join(', ') || 'none'}`)
}

export type SignedInUser = { email: string; id: string; client: SupabaseClient }

// Requests the magic link, follows it with supabase-js and checks that
// auth.getUser() answers with the same address. The project's auth sends mail
// at most once per second, so a refused request is retried rather than failed.
export async function signInWithMagicLink(tag: string): Promise<SignedInUser> {
	const email = `e2e-${tag}-${Date.now()}-${randomUUID().slice(0, 8)}@example.com`
	const client = newClient()

	let requested = false
	for (let attempt = 1; attempt <= 10 && !requested; attempt++) {
		const { error } = await client.auth.signInWithOtp({ email, options: { shouldCreateUser: true } })
		if (error === null) {
			requested = true
			break
		}
		const status = error.status ?? 0
		if (status !== 429 && status !== 503) throw new Error(`magic link for ${email}: ${status} ${error.message}`)
		await sleep(1200)
	}
	if (!requested) throw new Error(`magic link for ${email}: the project kept refusing with 429 or 503`)

	const mail = await waitForMagicLink(email)
	const link = new URL(mail.link)
	const tokenHash = link.searchParams.get('token')
	const type = link.searchParams.get('type')
	if (tokenHash === null || type === null) throw new Error(`the link in the mail to ${email} has no token or type: ${mail.link}`)

	const { data, error } = await client.auth.verifyOtp({ token_hash: tokenHash, type: type as 'signup' })
	if (error !== null) throw new Error(`verifyOtp for ${email}: ${error.message}`)
	if (data.user === null) throw new Error(`verifyOtp for ${email} returned no user`)

	const { data: current, error: userError } = await client.auth.getUser()
	if (userError !== null) throw new Error(`auth.getUser() for ${email}: ${userError.message}`)
	if (current.user?.email !== email) {
		throw new Error(`auth.getUser() answered ${current.user?.email ?? 'no user'}, expected ${email}`)
	}

	return { email, id: data.user.id, client }
}
