import assert from 'node:assert/strict'
import test from 'node:test'
import { DemoPlatform } from './platform.ts'

const tidepool = 'tdpqlmxwvrkhzncbaysf'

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
	assert.equal(platform.handle('GET', `/api/platform/projects/${ref}/site`, undefined).status, 409)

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
