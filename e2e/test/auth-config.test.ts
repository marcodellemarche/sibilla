// The auth URL settings: GET, PATCH, a magic link finishing on another origin,
// and an origin that is not allowed landing on the site URL instead. The
// settings go back to what they were at the end, also when a test fails.

import assert from 'node:assert/strict'
import test, { after } from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { sleep, waitForMagicLink } from '../src/clients.ts'
import { suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { target } from '../src/target.ts'

type AuthConfig = {
	site_url: string
	uri_allow_list: string
	disable_signup: boolean
	external_email_enabled: boolean
	external_anonymous_users_enabled: boolean
	mailer_autoconfirm: boolean
	external_phone_enabled: boolean
	smtp_max_frequency: number
}

const { projectRef, projectUrl, publishableKey } = suiteContext()
const configPath = `/v1/projects/${projectRef}/config/auth`
// The default a project whose owner set nothing has (decision 0020): a sign-in
// from its site lands back on the site, and the project URL may finish one too.
const siteUrl = target().sitePublicOrigin(projectRef)
const publicProjectUrl = target().projectPublicUrl(projectRef)
const defaultAllowList = `${siteUrl}/**,${publicProjectUrl}`

// appOrigin is the other origin the tests pretend to be a frontend on. Nothing
// serves it: what matters is the redirect GoTrue answers, which the tests read
// without following it.
const appOrigin = 'https://app.example.test'
const appURL = `${appOrigin}/welcome`
const evilOrigin = 'https://evil.example.test/'

// The settings the project had when the file started, which the hook at the end
// restores so the files after this one see the project as it was.
let original: AuthConfig | null = null

async function readConfig(): Promise<AuthConfig> {
	const response = await apiRequest(configPath)
	const body = (await response.json()) as AuthConfig | { message?: string }
	if (!response.ok) throw new Error(`GET config/auth answered ${response.status}: ${JSON.stringify(body)}`)
	return body as AuthConfig
}

async function patchConfig(body: Record<string, unknown>): Promise<{ status: number; body: unknown }> {
	const response = await apiRequest(configPath, target().platformToken(), {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(body),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

function kubectl(args: string[]): string {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		env: { ...process.env, KUBECONFIG: target().kubeconfigPath() },
	})
	if (result.status !== 0) {
		throw new Error(`kubectl ${args.join(' ')} exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
	}
	return result.stdout.trim()
}

// authEnv is what GoTrue is running with, read from the project's own pod: the
// settings reach it as environment variables, so this is where a change is
// visible without asking GoTrue anything.
function authEnv(): { siteURL: string; allowList: string; rolledOut: boolean } {
	const deploy = `${projectRef}-supabase-project-auth`
	// Only the pods that are running: exec into a completed one answers
	// "cannot exec into a container in a completed pod".
	const running = kubectl(['-n', projectRef, 'get', 'pods', '-l', 'app.kubernetes.io/name=auth',
		'-o', 'jsonpath={range .items[?(@.status.phase=="Running")]}{.metadata.name}{"\\n"}{end}'])
	const pods = running.split('\n').filter((name) => name.trim() !== '')
	let env = ''
	if (pods.length > 0) {
		try {
			env = kubectl(['-n', projectRef, 'exec', pods[0] as string, '--', 'printenv'])
		} catch {
			// During a rollout the old pod is still Running while its container
			// stops, and exec answers "container not found": not rolled out yet.
			return { siteURL: '', allowList: '', rolledOut: false }
		}
	}
	const values = new Map<string, string>()
	for (const line of env.split('\n')) {
		const [name, ...rest] = line.split('=')
		if (name !== undefined && name !== '') values.set(name, rest.join('='))
	}
	const generation = kubectl(['-n', projectRef, 'get', 'deployment', deploy, '-o', 'jsonpath={.metadata.generation}'])
	const observed = kubectl([
		'-n', projectRef, 'get', 'deployment', deploy,
		'-o', 'jsonpath={.status.observedGeneration}/{.status.updatedReplicas}/{.spec.replicas}',
	])
	const [seen, updated, wanted] = observed.split('/')
	return {
		siteURL: values.get('GOTRUE_SITE_URL') ?? '',
		allowList: values.get('GOTRUE_URI_ALLOW_LIST') ?? '',
		// One pod, and the Deployment has no rollout in flight: the env above is
		// the one serving the next request.
		rolledOut: pods.length === 1 && seen === generation && updated === wanted && wanted !== '0',
	}
}

// waitForAuthEnv waits until the auth Deployment carries these settings and its
// pods are the ones that have them. The reconciler picks a PATCH up on its next
// pass and the operator rolls the Deployment, so a minute is the bound.
async function waitForAuthEnv(siteURL: string, allowList: string, timeoutMs = 120000): Promise<void> {
	const deadline = Date.now() + timeoutMs
	let seen = 'nothing read yet'
	while (Date.now() < deadline) {
		const env = authEnv()
		seen = `GOTRUE_SITE_URL=${env.siteURL} GOTRUE_URI_ALLOW_LIST=${env.allowList} rolled out: ${env.rolledOut}`
		if (env.siteURL === siteURL && env.allowList === allowList && env.rolledOut) return
		await sleep(3000)
	}
	throw new Error(`the auth Deployment did not get the settings within ${timeoutMs / 1000}s; last seen: ${seen}`)
}

// requestMagicLink asks for a magic link that lands back on redirectTo. The
// project's auth sends mail at most once per second and 30 times an hour, so a
// refused request is retried rather than failed.
async function requestMagicLink(redirectTo: string): Promise<string> {
	const email = `e2e-auth-config-${Date.now()}-${randomUUID().slice(0, 8)}@example.com`
	const client = createClient(projectUrl, publishableKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})

	let requested = false
	for (let attempt = 1; attempt <= 10 && !requested; attempt++) {
		const { error } = await client.auth.signInWithOtp({
			email,
			options: { shouldCreateUser: true, emailRedirectTo: redirectTo },
		})
		if (error === null) {
			requested = true
			break
		}
		const status = error.status ?? 0
		if (status !== 429 && status !== 503) throw new Error(`magic link to ${redirectTo}: ${status} ${error.message}`)
		await sleep(1200)
	}
	if (!requested) throw new Error(`magic link to ${redirectTo}: the project kept refusing with 429 or 503`)

	const mail = await waitForMagicLink(email)
	return mail.link
}

// followLink asks for the redirect the link answers, without following it: the
// Location header is what a browser would go to.
async function followLink(link: string): Promise<{ status: number; location: string }> {
	const response = await fetch(target().hostUrl(link), { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	return { status: response.status, location: response.headers.get('location') ?? '' }
}

// redirectOf asks for one magic link to redirectTo and answers where following
// it goes.
async function redirectOf(redirectTo: string): Promise<string> {
	const { status, location } = await followLink(await requestMagicLink(redirectTo))
	assert.equal(status, 303, `following the link to ${redirectTo} answered ${status}, want GoTrue's 303`)
	return location
}

test('GET answers the site default before any change', async () => {
	const config = await readConfig()
	original = config

	assert.equal(config.site_url, siteUrl, `site_url is ${config.site_url}, want the site URL`)
	const entries = config.uri_allow_list.split(',').map((entry) => entry.trim())
	assert.deepEqual(entries, [`${siteUrl}/**`, publicProjectUrl], `uri_allow_list is ${config.uri_allow_list}, want the site and the project URL`)

	// The settings the platform fixes, with the value it really sets.
	assert.equal(config.disable_signup, false, 'disable_signup is not false')
	assert.equal(config.external_email_enabled, true, 'external_email_enabled is not true')
	assert.equal(config.external_anonymous_users_enabled, false, 'external_anonymous_users_enabled is not false')
	assert.equal(config.mailer_autoconfirm, false, 'mailer_autoconfirm is not false')
	assert.equal(config.external_phone_enabled, false, 'external_phone_enabled is not false')
	assert.equal(config.smtp_max_frequency, 1, `smtp_max_frequency is ${config.smtp_max_frequency}, want 1`)
})

test('PATCH changes the settings and GET agrees', async () => {
	const patched = await patchConfig({ site_url: appOrigin, uri_allow_list: `${appOrigin}/**` })
	assert.equal(patched.status, 200, `PATCH answered ${patched.status}: ${JSON.stringify(patched.body)}`)
	const answer = patched.body as AuthConfig
	assert.equal(answer.site_url, appOrigin, `the PATCH answer says site_url ${answer.site_url}`)
	assert.equal(answer.uri_allow_list, `${appOrigin}/**`, `the PATCH answer says uri_allow_list ${answer.uri_allow_list}`)

	const config = await readConfig()
	assert.deepEqual(config, answer, `GET answers ${JSON.stringify(config)}, the PATCH answered ${JSON.stringify(answer)}`)
})

test('the settings reach the project auth within two minutes', async () => {
	await waitForAuthEnv(appOrigin, `${appOrigin}/**`)
})

test('a frontend on another origin finishes a magic link', async () => {
	const location = await redirectOf(appURL)
	assert.ok(location.startsWith(appURL), `the redirect went to ${location}, want ${appURL}`)
	assert.match(location, /[#&]access_token=/, `the redirect to ${location} carries no access_token`)
	assert.match(location, /[#&]refresh_token=/, `the redirect to ${location} carries no refresh_token`)
})

test('an origin that is not allowed lands on the site URL', async () => {
	const location = await redirectOf(evilOrigin)
	assert.ok(
		!location.startsWith(evilOrigin),
		`a redirect to an origin the allow list does not hold landed on ${location}`,
	)
	assert.ok(location.startsWith(appOrigin), `the redirect landed on ${location}, want the site URL ${appOrigin}`)
})

test('PATCH refuses what it cannot set and changes nothing', async () => {
	const before = await readConfig()

	const refused: { name: string; body: Record<string, unknown>; says: string }[] = [
		{ name: 'a relative site_url', body: { site_url: '/app' }, says: 'site_url' },
		{ name: 'an entry that is not a URL', body: { uri_allow_list: 'not a url' }, says: 'uri_allow_list' },
		{ name: 'a field we do not support', body: { jwt_exp: 7200 }, says: 'jwt_exp' },
	]
	for (const one of refused) {
		const answer = await patchConfig(one.body)
		assert.equal(answer.status, 400, `${one.name} answered ${answer.status}: ${JSON.stringify(answer.body)}`)
		const message = (answer.body as { message?: string }).message ?? ''
		assert.ok(message.includes(one.says), `the refusal of ${one.name} does not name ${one.says}: ${message}`)

		const after = await readConfig()
		assert.equal(after.site_url, before.site_url, `${one.name} changed site_url to ${after.site_url}`)
		assert.equal(after.uri_allow_list, before.uri_allow_list, `${one.name} changed uri_allow_list to ${after.uri_allow_list}`)
	}
})

test('another organization gets 404 on both routes', async () => {
	const outsider = target().bootstrapUser({
		email: `auth-config-outsider-${Date.now()}@${target().domain}`,
		orgSlug: 'auth-config-outsider',
		orgName: 'Auth Config Outsider',
	})

	const read = await apiRequest(configPath, outsider)
	assert.equal(read.status, 404, `an outsider reading the config got ${read.status}`)

	const write = await apiRequest(configPath, outsider, {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ site_url: evilOrigin }),
	})
	assert.equal(write.status, 404, `an outsider writing the config got ${write.status}`)
})

// The settings go back to what they were, also when a test above failed: the
// files after this one sign in through the project's own URL.
after(async () => {
	if (original === null) return
	const restored = await patchConfig({ site_url: original.site_url, uri_allow_list: original.uri_allow_list })
	if (restored.status !== 200) {
		throw new Error(`restoring the auth settings answered ${restored.status}: ${JSON.stringify(restored.body)}`)
	}
	await waitForAuthEnv(original.site_url, original.uri_allow_list)
	if (original.site_url !== siteUrl || original.uri_allow_list !== defaultAllowList) {
		// The project had settings of its own before this file ran: they are back
		// and a link to the project URL goes where they say.
		const location = await redirectOf(`${projectUrl}/welcome`)
		if (!location.startsWith(original.site_url)) {
			throw new Error(`the settings were restored, but a magic link still lands on ${location}`)
		}
		return
	}
	// The default is back: a sign-in that names no allowed origin lands on the
	// site, which is what the files after this one see.
	const location = await redirectOf(`${projectUrl}/welcome`)
	if (!location.startsWith(siteUrl)) {
		throw new Error(`the default was restored, but a magic link lands on ${location}, not on ${siteUrl}`)
	}
})
