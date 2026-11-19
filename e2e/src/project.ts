// The project, created and deleted through the platform API with a token from
// env-bootstrap, and the address of its database on the platform's 5432.

import { platformToken, type ProjectKeys } from './env.ts'

const createTimeoutMs = 20 * 60 * 1000

const apiUrl = 'http://api.sibilla.localhost:18000'

async function requestJson(path: string, init: RequestInit, what: string): Promise<{ status: number; body: unknown }> {
	const response = await fetch(`${apiUrl}${path}`, { ...init, signal: AbortSignal.timeout(30000) })
	const body = await response.json().catch(() => null)
	if (!response.ok && body === null) {
		throw new Error(`${what} answered ${response.status} with no JSON body`)
	}
	return { status: response.status, body }
}

export async function createProject(name: string): Promise<ProjectKeys> {
	const token = platformToken()
	const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }

	// The token's first organization is where every project of this suite
	// lives; the API requires it on create.
	const orgs = await requestJson('/v1/organizations', { headers }, 'GET /v1/organizations')
	if (orgs.status !== 200) throw new Error(`reading the organizations failed (${orgs.status})`)
	const org = (orgs.body as { id?: string }[])[0]?.id
	if (org === undefined) throw new Error(`the token has no organization: ${JSON.stringify(orgs.body)}`)

	const created = await requestJson(
		'/v1/projects',
		{ method: 'POST', headers, body: JSON.stringify({ name, organization_slug: org }) },
		'POST /v1/projects',
	)
	if (created.status !== 201) {
		throw new Error(`creating project ${name} failed (${created.status}): ${JSON.stringify(created.body)}`)
	}
	const ref = (created.body as { ref?: string }).ref
	if (ref === undefined || ref.length !== 20) {
		throw new Error(`the platform returned ref ${JSON.stringify(ref)}, want 20 lowercase letters`)
	}
	console.log(`   > project created, ref ${ref}`)

	const deadline = Date.now() + createTimeoutMs
	let status = ''
	while (status !== 'ACTIVE_HEALTHY') {
		if (Date.now() > deadline) {
			throw new Error(`project ${ref} was ${status || 'not reported'} after 20 minutes`)
		}
		await new Promise((resolve) => setTimeout(resolve, 5000))
		const shown = await requestJson(`/v1/projects/${ref}`, { headers }, `GET /v1/projects/${ref}`)
		if (shown.status === 404) throw new Error(`project ${ref} disappeared while coming up`)
		if (shown.status !== 200) throw new Error(`reading project ${ref} failed (${shown.status})`)
		const project = shown.body as { status?: string }
		status = project.status ?? ''
		if (status === 'INIT_FAILED') throw new Error(`project ${ref} failed to install`)
	}
	console.log(`   > project ${status}`)

	const keys = await requestJson(`/v1/projects/${ref}/api-keys?reveal=true`, { headers }, 'GET api-keys')
	if (keys.status !== 200) throw new Error(`reading the keys of ${ref} failed (${keys.status})`)
	const byType = new Map((keys.body as { type: string; api_key: string }[]).map((k) => [k.type, k.api_key]))
	const publishable = byType.get('publishable')
	const secret = byType.get('secret')
	if (publishable === undefined || secret === undefined) {
		throw new Error(`the api-keys answer has no publishable or secret key: ${JSON.stringify(keys.body)}`)
	}

	return {
		projectRef: ref,
		projectName: name,
		publishableKey: publishable,
		secretKey: secret,
		projectUrl: `http://${ref}.sibilla.localhost:18000`,
	}
}

export async function deleteProject(ref: string): Promise<void> {
	const token = platformToken()
	const headers = { Authorization: `Bearer ${token}` }
	const deleted = await requestJson(`/v1/projects/${ref}`, { method: 'DELETE', headers }, `DELETE /v1/projects/${ref}`)
	if (deleted.status !== 200) {
		throw new Error(`deleting project ${ref} failed (${deleted.status}): ${JSON.stringify(deleted.body)}`)
	}
	const deadline = Date.now() + 15 * 60 * 1000
	while (true) {
		const shown = await requestJson(`/v1/projects/${ref}`, { headers }, `GET /v1/projects/${ref}`)
		if (shown.status === 404) return
		if (Date.now() > deadline) throw new Error(`project ${ref} still answers ${shown.status} after 15 minutes`)
		await new Promise((resolve) => setTimeout(resolve, 5000))
	}
}

// The login role the CLI mints when it has no password. The suite mints its
// own for the psql steps, so nothing in the run needs the database password.
export type LoginRole = { role: string; password: string; ttlSeconds: number }

export async function loginRole(ref: string): Promise<LoginRole> {
	const token = platformToken()
	const response = await fetch(`${apiUrl}/v1/projects/${ref}/cli/login-role`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
		body: JSON.stringify({ read_only: false }),
		signal: AbortSignal.timeout(30000),
	})
	const body = (await response.json().catch(() => null)) as
		| { role?: string; password?: string; ttl_seconds?: number; message?: string }
		| null
	if (response.status !== 201 || body === null) {
		throw new Error(`minting a login role for ${ref} answered ${response.status}: ${JSON.stringify(body)}`)
	}
	if (!body.role || !body.password || !body.ttl_seconds) {
		throw new Error(`the login role answer is missing a field: ${JSON.stringify(body)}`)
	}
	return { role: body.role, password: body.password, ttlSeconds: body.ttl_seconds }
}
