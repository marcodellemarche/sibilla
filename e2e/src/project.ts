// The project, created and deleted through the platform API with a token from
// env-bootstrap, plus the port-forward the CLI needs to reach the project's
// Postgres, which the cluster does not expose.

import { spawn, spawnSync } from 'node:child_process'
import { createServer } from 'node:net'
import {
	kubeconfigPath,
	platformToken,
	type ProjectKeys,
} from './env.ts'

const portForwardReadyMs = 30000
const createTimeoutMs = 20 * 60 * 1000

function run(command: string, args: string[], env: NodeJS.ProcessEnv = process.env): { status: number | null; output: string } {
	const result = spawnSync(command, args, { encoding: 'utf8', env })
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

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

	// Dev only: the port-forwarded `db push` still needs the database
	// password, which the Management API does not expose.
	const password = dbPassword(ref)
	if (password === '') throw new Error(`the secret of ${ref} has no database password`)

	return {
		projectRef: ref,
		projectName: name,
		publishableKey: publishable,
		secretKey: secret,
		dbPassword: password,
		projectUrl: `http://${ref}.sibilla.localhost:18000`,
	}
}

function dbPassword(ref: string): string {
	const { status, output } = run('kubectl', [
		'get', 'secret', '-n', ref, `${ref}-supabase-project-postgres-auth`,
		'-o', 'go-template={{index .data "password" | base64decode}}',
	], { ...process.env, KUBECONFIG: kubeconfigPath })
	if (status !== 0) throw new Error(`cannot read the database secret of ${ref}:\n${output}`)
	return output.trimEnd()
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

async function freePort(): Promise<number> {
	return await new Promise((resolve, reject) => {
		const server = createServer()
		server.once('error', reject)
		server.listen(0, '127.0.0.1', () => {
			const address = server.address()
			if (address === null || typeof address === 'string') {
				server.close()
				reject(new Error('cannot pick a free local port'))
				return
			}
			server.close(() => resolve(address.port))
		})
	})
}

export type PortForward = { localPort: number; stop: () => void }

// Bound to the pod the Service pointed at when it started, and the suite never
// restarts Postgres, so one forward lasts the run.
export async function startPortForward(ref: string): Promise<PortForward> {
	const localPort = await freePort()
	const service = `svc/${ref}-supabase-project-postgres`
	const child = spawn('kubectl', ['port-forward', '-n', ref, service, `${localPort}:5432`], {
		env: { ...process.env, KUBECONFIG: kubeconfigPath },
		stdio: ['ignore', 'pipe', 'pipe'],
	})

	const stop = (): void => {
		if (child.exitCode === null && child.signalCode === null) child.kill('SIGTERM')
	}

	await new Promise<void>((resolve, reject) => {
		let seen = ''
		const timer = setTimeout(() => {
			stop()
			reject(new Error(`kubectl port-forward to ${service} did not start in ${portForwardReadyMs / 1000}s:\n${seen}`))
		}, portForwardReadyMs)
		const onData = (chunk: Buffer): void => {
			seen += chunk.toString()
			if (seen.includes(`Forwarding from 127.0.0.1:${localPort}`)) {
				clearTimeout(timer)
				resolve()
			}
		}
		child.stdout?.on('data', onData)
		child.stderr?.on('data', onData)
		child.once('exit', (code) => {
			clearTimeout(timer)
			reject(new Error(`kubectl port-forward to ${service} exited ${code}:\n${seen}`))
		})
	})

	return { localPort, stop }
}

export function databaseUrl(keys: ProjectKeys, localPort: number): string {
	return `postgresql://postgres:${encodeURIComponent(keys.dbPassword)}@127.0.0.1:${localPort}/postgres`
}
