#!/usr/bin/env node
// Exercises one project through its Envoy with supabase-js: two users, row-level
// security on notes, a storage round trip and a Realtime insert event.
//
//   node clients.mjs --url http://127.0.0.1:18003 --key sb_publishable_... --state file.json
//   node clients.mjs ... --state file.json --reuse
//
// Without --reuse it signs up two new users and records them in the state file.
// With --reuse it signs in the users from the state file and checks that the notes
// and the file recorded there are still there, which is what an upgrade must keep.

import { createClient } from '@supabase/supabase-js'
import { readFileSync, writeFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

const args = process.argv.slice(2)
const flag = (name, fallback) => {
	const at = args.indexOf(`--${name}`)
	return at >= 0 ? args[at + 1] : fallback
}
const url = flag('url')
const key = flag('key')
const statePath = flag('state')
const reuse = args.includes('--reuse')
const bucket = 'spike'
const realtimeBudgetMs = 10000

if (!url || !key || !statePath) {
	console.error('usage: clients.mjs --url URL --key KEY --state FILE [--reuse]')
	process.exit(2)
}

let failed = 0
const check = (name, ok, detail = '') => {
	console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ': ' + detail : ''}`)
	if (!ok) failed++
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

const state = reuse ? JSON.parse(readFileSync(statePath, 'utf8')) : { users: [], notes: {}, files: {} }

function clientFor() {
	return createClient(url, key, { auth: { persistSession: false, autoRefreshToken: false } })
}

async function signUp(email, password) {
	const supabase = clientFor()
	const { data, error } = await supabase.auth.signUp({ email, password })
	if (error) throw new Error(`sign-up ${email}: ${error.message}`)
	if (!data.session) throw new Error(`sign-up ${email}: no session, email confirmation is on`)
	return { supabase, user: data.user, session: data.session }
}

async function signIn(email, password) {
	const supabase = clientFor()
	const { data, error } = await supabase.auth.signInWithPassword({ email, password })
	if (error) throw new Error(`sign-in ${email}: ${error.message}`)
	return { supabase, user: data.user, session: data.session }
}

async function signInChecked(label, email, password) {
	const { supabase, user } = await signIn(email, password)
	const { data } = await supabase.auth.getUser()
	check(label, data?.user?.id === user.id, `uid ${user.id}`)
	return { supabase, user }
}

// Waits for an INSERT on public.notes that the subscriber is allowed to see.
// A fresh project can take a few seconds before Realtime streams changes, so a
// silent attempt is retried; every attempt still has the same 10s budget.
async function waitForInsert(supabase, uid, insert) {
	const channel = supabase.channel(`notes-${uid}-${randomUUID().slice(0, 8)}`)
	const arrived = new Promise((resolve) => {
		channel.on('postgres_changes', { event: 'INSERT', schema: 'public', table: 'notes' }, resolve)
	})
	const subscribed = new Promise((resolve) => {
		channel.subscribe((status) => {
			if (status === 'SUBSCRIBED' || status === 'CHANNEL_ERROR' || status === 'TIMED_OUT') resolve(status)
		})
	})
	const status = await Promise.race([subscribed, sleep(realtimeBudgetMs).then(() => 'TIMEOUT')])
	if (status !== 'SUBSCRIBED') {
		await supabase.removeChannel(channel)
		return { ok: false, detail: `channel ${status}` }
	}
	await insert()
	const payload = await Promise.race([arrived, sleep(realtimeBudgetMs).then(() => null)])
	await supabase.removeChannel(channel)
	if (!payload) return { ok: false, detail: `no INSERT within ${realtimeBudgetMs / 1000}s` }
	return { ok: true, detail: `INSERT for owner ${payload.new?.owner}` }
}

async function main() {
	const run = randomUUID().slice(0, 8)
	let users

	if (reuse) {
		users = []
		for (const saved of state.users) {
			const { supabase, user } = await signInChecked(`sign-in ${saved.email}`, saved.email, saved.password)
			users.push({ ...saved, supabase, user })
		}
	} else {
		users = []
		for (const name of ['a', 'b']) {
			const email = `spike-${name}-${run}@example.com`
			const password = `spike-password-${run}`
			const { supabase, user } = await signUp(email, password)
			check(`sign-up ${name}`, Boolean(user?.id), `${email} uid ${user?.id}`)
			const signedIn = await signInChecked(`sign-in ${name}`, email, password)
			users.push({ name, email, password, supabase: signedIn.supabase, user: signedIn.user })
			state.notes[email] = []
			state.files[email] = null
		}
		state.users = users.map(({ email, password }) => ({ email, password }))
	}

	// Each user inserts a note; the RLS policy is the only thing that puts the owner there.
	for (const u of users) {
		const body = `note ${u.name ?? u.email} ${randomUUID()}`
		const { data, error } = await u.supabase.from('notes').insert({ body }).select().single()
		const ok = !error && data?.owner === u.user.id && data?.body === body
		check(`insert note ${u.name ?? u.email}`, ok, error ? error.message : `id ${data?.id}`)
		if (ok) {
			state.notes[u.email].push(body)
			u.body = body
		}
	}

	// Each user reads the table; it must contain only rows it owns.
	for (const u of users) {
		const { data, error } = await u.supabase.from('notes').select('id, owner, body')
		const rows = data ?? []
		const foreign = rows.filter((row) => row.owner !== u.user.id)
		const own = new Set(rows.filter((row) => row.owner === u.user.id).map((row) => row.body))
		const missing = (state.notes[u.email] ?? []).filter((body) => !own.has(body))
		check(
			`row-level security ${u.name ?? u.email}`,
			!error && rows.length > 0 && foreign.length === 0 && missing.length === 0,
			error ? error.message : `${rows.length} rows, ${foreign.length} foreign, ${missing.length} own missing`,
		)
	}

	// Storage round trip in the public bucket.
	for (const u of users) {
		const label = u.name ?? u.email
		if (reuse) {
			const saved = state.files[u.email]
			if (!saved) {
				check(`storage previous file ${label}`, false, 'not recorded in the state file')
				continue
			}
			const { data, error } = await u.supabase.storage.from(bucket).download(saved.path)
			const text = error ? null : await data.text()
			check(`storage previous file ${label}`, text === saved.content, error ? error.message : saved.path)
			continue
		}
		const content = `spike file ${label} ${randomUUID()}`
		const path = `${u.user.id}/${run}.txt`
		const upload = await u.supabase.storage.from(bucket).upload(path, content, { contentType: 'text/plain' })
		check(`storage upload ${label}`, !upload.error, upload.error ? upload.error.message : path)
		const download = await u.supabase.storage.from(bucket).download(path)
		const text = download.error ? null : await download.data.text()
		check(`storage download ${label}`, text === content, download.error ? download.error.message : path)
		if (!upload.error) state.files[u.email] = { path, content }
	}

	// Realtime Postgres Changes: an insert made by the subscriber must arrive. Only the
	// first user subscribes, which is enough to show that the path works.
	const watcher = users[0]
	let result = { ok: false, detail: 'not attempted' }
	const attempts = []
	for (let attempt = 1; attempt <= 3 && !result.ok; attempt++) {
		const body = `realtime ${watcher.email} ${randomUUID()}`
		result = await waitForInsert(watcher.supabase, watcher.user.id, async () => {
			const { error } = await watcher.supabase.from('notes').insert({ body })
			if (error) throw new Error(error.message)
		})
		attempts.push(`attempt ${attempt}: ${result.detail}`)
		if (result.ok) state.notes[watcher.email].push(body)
	}
	check(
		`realtime insert for one user (${watcher.name ?? watcher.email})`,
		result.ok,
		result.ok ? result.detail : attempts.join(', '),
	)

	writeFileSync(statePath, JSON.stringify(state, null, 2))
	console.log(`Result: ${failed} check(s) failed`)
	process.exit(failed === 0 ? 0 : 1)
}

main().catch((error) => {
	console.log(`FAIL clients: ${error.message}`)
	console.log('Result: 1 check(s) failed')
	process.exit(1)
})
