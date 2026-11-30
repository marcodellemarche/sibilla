import assert from 'node:assert/strict'
import test from 'node:test'
import { DemoPlatform } from './platform.ts'

const tidepool = 'tdpqlmxwvrkhzncbaysf'
const flyer = 'flyersqkmwzvhxbcnpta'

type Shown = { ref: string; name: string; status: string }

function signedIn(): { platform: DemoPlatform; clock: { now: number } } {
	const clock = { now: Date.parse('2026-11-28T12:00:00Z') }
	const platform = new DemoPlatform(() => clock.now)
	assert.equal(platform.handle('POST', '/_console/sign-in', { email: 'visitor@example.com', password: 'x' }).status, 200)
	return { platform, clock }
}

test('nothing but the session answers before the sign-in', () => {
	const platform = new DemoPlatform()
	assert.equal(platform.handle('GET', '/_console/session', undefined).status, 401)
	assert.equal(platform.handle('GET', '/api/v1/projects', undefined).status, 401)
	assert.equal(platform.handle('POST', '/_console/sign-in', { email: '', password: 'x' }).status, 400)
	assert.equal(platform.handle('POST', '/_console/sign-in', { email: 'a@example.com', password: 'x' }).status, 200)
	assert.deepEqual(platform.handle('GET', '/_console/session', undefined).body, {
		email: 'a@example.com',
		csrf: 'demo',
		platform: 'https://sibilla.example.com',
	})
})

test('a new project comes up by itself and a deleted one goes', () => {
	const { platform, clock } = signedIn()
	const created = platform.handle('POST', '/api/v1/projects', { organization_slug: 'lantern-works', name: ' harbor ' })
	assert.equal(created.status, 201)
	const { ref, name, status } = created.body as { ref: string; name: string; status: string }
	assert.match(ref, /^[a-z0-9]{20}$/)
	assert.equal(name, 'harbor')
	assert.equal(status, 'COMING_UP')
	// The site does not wait for the backend, the keys do.
	assert.equal(platform.handle('GET', `/api/platform/projects/${ref}/site`, undefined).status, 200)
	assert.deepEqual(platform.handle('GET', `/api/v1/projects/${ref}/api-keys`, undefined).body, [])

	clock.now += 10000
	assert.equal((platform.handle('GET', `/api/v1/projects/${ref}`, undefined).body as { status: string }).status, 'ACTIVE_HEALTHY')

	assert.equal(platform.handle('DELETE', `/api/v1/projects/${ref}`, undefined).status, 204)
	assert.equal((platform.handle('GET', `/api/v1/projects/${ref}`, undefined).body as { status: string }).status, 'GOING_DOWN')
	clock.now += 5000
	assert.equal(platform.handle('GET', `/api/v1/projects/${ref}`, undefined).status, 404)
})

test('a rollback moves the live deploy', () => {
	const { platform } = signedIn()
	const site = (): { live: number | null } => platform.handle('GET', `/api/platform/projects/${tidepool}/site`, undefined).body as { live: number }
	assert.equal(site().live, 6)
	const answer = platform.handle('POST', `/api/platform/projects/${tidepool}/site/rollback`, { number: 3 })
	assert.equal((answer.body as { number: number; live: boolean }).number, 3)
	assert.equal(site().live, 3)
	assert.equal(platform.handle('POST', `/api/platform/projects/${tidepool}/site/rollback`, { number: 99 }).status, 404)
})

test('a domain added waits, then gets its certificate', () => {
	const { platform, clock } = signedIn()
	const added = platform.handle('POST', `/api/platform/projects/${tidepool}/site/domains`, { host: 'Shop.Example.com.' })
	assert.equal(added.status, 201)
	assert.equal((added.body as { host: string; state: string }).host, 'shop.example.com')
	assert.equal(platform.handle('POST', `/api/platform/projects/${tidepool}/site/domains`, { host: 'shop.example.com' }).status, 409)
	clock.now += 30000
	const listed = platform.handle('GET', `/api/platform/projects/${tidepool}/site/domains`, undefined).body as {
		domains: { host: string; state: string }[]
	}
	assert.equal(listed.domains.find((one) => one.host === 'shop.example.com')?.state, 'ready')
	assert.equal(listed.domains.find((one) => one.host === 'www.tidepool.example.com')?.state, 'waiting')
})

test('tokens, settings and secrets change for the visit', () => {
	const { platform } = signedIn()
	const created = platform.handle('POST', '/api/platform/access-tokens', { name: 'ci', expires_in_hours: 24 })
	assert.match((created.body as { access_token: string }).access_token, /^sbp_[0-9a-f]{40}$/)
	const id = (created.body as { id: string }).id
	assert.equal(platform.handle('DELETE', `/api/platform/access-tokens/${id}`, undefined).status, 204)
	const tokens = platform.handle('GET', '/api/platform/access-tokens', undefined).body as { id: string; revoked_at: string | null }[]
	assert.notEqual(tokens.find((one) => one.id === id)?.revoked_at, null)

	const patched = platform.handle('PATCH', `/api/v1/projects/${tidepool}/config/auth`, {
		site_url: 'https://shore.example.com',
		mailer_subjects_magic_link: '',
	})
	const auth = patched.body as { site_url: string; mailer_subjects_magic_link: string | null }
	assert.equal(auth.site_url, 'https://shore.example.com')
	assert.equal(auth.mailer_subjects_magic_link, null)

	platform.handle('POST', `/api/v1/projects/${tidepool}/secrets`, [{ name: 'NEW_ONE', value: 'v' }])
	platform.handle('DELETE', `/api/v1/projects/${tidepool}/secrets`, ['STRIPE_SECRET'])
	const names = (platform.handle('GET', `/api/v1/projects/${tidepool}/secrets`, undefined).body as { name: string }[]).map((one) => one.name)
	assert.deepEqual(names.sort(), ['NEW_ONE', 'REMINDER_FROM'])
})

test('a sign-out ends the session', () => {
	const { platform } = signedIn()
	assert.equal(platform.handle('POST', '/_console/sign-out', undefined).status, 204)
	assert.equal(platform.handle('GET', '/api/v1/projects', undefined).status, 401)
})

test('a project made without a backend has its site and refuses the backend routes', () => {
	const { platform } = signedIn()
	const created = platform.handle('POST', '/api/v1/projects', { organization_slug: 'lantern-works', name: 'leaflet', backend: false })
	assert.equal(created.status, 201)
	const { ref, status } = created.body as Shown
	assert.equal(status, 'INACTIVE')
	assert.equal(platform.handle('GET', `/api/platform/projects/${ref}/site`, undefined).status, 200)
	for (const path of [`/api/v1/projects/${ref}/api-keys`, `/api/v1/projects/${ref}/secrets`, `/api/platform/projects/${ref}/backups`]) {
		const answer = platform.handle('GET', path, undefined)
		assert.equal(answer.status, 409, `${path} answered ${answer.status}`)
		assert.match((answer.body as { message: string }).message, /has no backend/)
	}
})

test('a backend added comes up with new keys, and one removed leaves the site', () => {
	const { platform, clock } = signedIn()
	const shown = (): Shown => platform.handle('GET', `/api/v1/projects/${flyer}`, undefined).body as Shown
	const site = (): unknown => platform.handle('GET', `/api/platform/projects/${flyer}/site`, undefined).body
	const before = site()
	assert.equal(shown().status, 'INACTIVE')

	const added = platform.handle('POST', `/api/platform/projects/${flyer}/backend`, undefined)
	assert.equal(added.status, 202)
	assert.equal((added.body as Shown).status, 'COMING_UP')
	assert.equal(platform.handle('POST', `/api/platform/projects/${flyer}/backend`, undefined).status, 409)
	clock.now += 10000
	assert.equal(shown().status, 'ACTIVE_HEALTHY')
	const keys = platform.handle('GET', `/api/v1/projects/${flyer}/api-keys`, undefined).body as { api_key: string }[]
	assert.match(keys[0]?.api_key ?? '', /^sb_publishable_/)
	assert.deepEqual(site(), before)

	assert.equal(platform.handle('DELETE', `/api/platform/projects/${flyer}/backend`, { name: 'not flyer' }).status, 400)
	const removed = platform.handle('DELETE', `/api/platform/projects/${flyer}/backend`, { name: 'flyer' })
	assert.equal(removed.status, 202)
	assert.equal((removed.body as Shown).status, 'PAUSING')
	assert.equal(platform.handle('DELETE', `/api/platform/projects/${flyer}/backend`, { name: 'flyer' }).status, 409)
	clock.now += 5000
	assert.equal(shown().status, 'INACTIVE')
	assert.deepEqual(site(), before)
	assert.equal(platform.handle('GET', `/api/v1/projects/${flyer}/api-keys`, undefined).status, 409)

	// A second backend has keys of its own.
	platform.handle('POST', `/api/platform/projects/${flyer}/backend`, undefined)
	clock.now += 10000
	const again = platform.handle('GET', `/api/v1/projects/${flyer}/api-keys`, undefined).body as { api_key: string }[]
	assert.notEqual(again[0]?.api_key, keys[0]?.api_key)
})

const postcard = 'pstcrdvnhqmwzlkxbyje'

test('an image deploy goes pending on a rollback and live once its app is ready', () => {
	const { platform, clock } = signedIn()
	type Shown = { live: number | null; pending: number | null; deploys: { number: number; state: string; reason: string }[] }
	const site = (): Shown => platform.handle('GET', `/api/platform/projects/${postcard}/site`, undefined).body as Shown
	assert.equal(site().live, 4)
	assert.equal(site().pending, null)

	const answer = platform.handle('POST', `/api/platform/projects/${postcard}/site/rollback`, { number: 5 })
	assert.equal(answer.status, 202)
	assert.equal((answer.body as { state: string }).state, 'pending')
	assert.equal(site().live, 4)
	assert.equal(site().pending, 5)
	assert.equal(platform.handle('POST', `/api/platform/projects/${postcard}/site/rollback`, { number: 5 }).status, 409)

	clock.now += 7000
	assert.equal(site().live, 5)
	assert.equal(site().pending, null)

	// A deploy of files replaces an image on its way.
	platform.handle('POST', `/api/platform/projects/${postcard}/site/rollback`, { number: 3 })
	assert.equal(platform.handle('POST', `/api/platform/projects/${postcard}/site/rollback`, { number: 2 }).status, 200)
	assert.equal(site().live, 2)
	assert.equal(site().deploys.find((one) => one.number === 3)?.reason, 'deploy 2 replaced it before it was ready')
})

test('the variables of an app are names only, and a change is refused whole', () => {
	const { platform } = signedIn()
	const env = `/api/platform/projects/${postcard}/app/env`
	const names = (): string[] =>
		(platform.handle('GET', env, undefined).body as { variables: { name: string }[] }).variables.map((one) => one.name)
	assert.deepEqual(names(), ['DATABASE_URL', 'NEXT_PUBLIC_SITE_URL', 'STRIPE_SECRET'])

	const set = platform.handle('PUT', env, { set: { RESEND_API_KEY: 're_123' }, unset: ['STRIPE_SECRET'] })
	assert.equal(set.status, 200)
	assert.ok(!JSON.stringify(set.body).includes('re_123'), 'a value came back')
	assert.deepEqual(names(), ['DATABASE_URL', 'NEXT_PUBLIC_SITE_URL', 'RESEND_API_KEY'])

	assert.equal(platform.handle('PUT', env, { set: { PORT: '80' } }).status, 400)
	assert.equal(platform.handle('PUT', env, { set: { 'NOT-A-NAME': 'x' } }).status, 400)
	assert.equal(platform.handle('PUT', env, { set: { A: 'x' }, unset: ['A'] }).status, 400)
	assert.equal(platform.handle('PUT', env, { set: {}, unset: [] }).status, 400)
	assert.deepEqual(names(), ['DATABASE_URL', 'NEXT_PUBLIC_SITE_URL', 'RESEND_API_KEY'])
})

test('the registry credentials are set and cleared, never with the password', () => {
	const { platform } = signedIn()
	const registry = `/api/platform/projects/${postcard}/app/registry`
	assert.equal((platform.handle('GET', registry, undefined).body as { registry: string }).registry, 'ghcr.io')
	const set = platform.handle('PUT', registry, { registry: 'registry.example.com:5000', username: 'ci', password: 'hunter2' })
	assert.equal(set.status, 200)
	assert.ok(!JSON.stringify(set.body).includes('hunter2'), 'the password came back')
	assert.equal(platform.handle('PUT', registry, { registry: 'https://ghcr.io', username: 'ci', password: 'x' }).status, 400)
	assert.equal(platform.handle('DELETE', registry, undefined).status, 204)
	assert.equal(platform.handle('GET', registry, undefined).status, 404)
	assert.equal(platform.handle('DELETE', registry, undefined).status, 404)
})

test('the logs are text, of the current run or the previous one, and only while an app runs', () => {
	const { platform } = signedIn()
	const logs = platform.handle('GET', `/api/platform/projects/${postcard}/app/logs?tail=2&previous=false`, undefined)
	assert.equal(logs.status, 200)
	assert.equal(logs.text?.trim().split('\n').length, 2)
	assert.match(logs.text ?? '', /GET \/cards\/new/)
	const previous = platform.handle('GET', `/api/platform/projects/${postcard}/app/logs?tail=200&previous=true`, undefined)
	assert.match(previous.text ?? '', /heap out of memory/)
	assert.equal(platform.handle('GET', `/api/platform/projects/${tidepool}/app/logs?tail=200&previous=false`, undefined).status, 404)
})
