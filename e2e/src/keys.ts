// The pieces the keys test needs: deploying one verify_jwt function with the
// CLI, and reading the key and signing-key lists from the platform API.

import { cpSync, mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { cli } from './cli.ts'
import { e2eRoot, suiteContext } from './env.ts'
import { target } from './target.ts'

// deployWithShared deploys the suite's functions from a throwaway copy of
// e2e/supabase linked to the suite's project, and returns the CLI options for
// a later redeploy. withshared keeps verify_jwt true, the default.
export async function deployVerifyJwtFunction(tag: string) {
	const { projectRef, platformToken, cliProfile } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), `sibilla-cli-${tag}-`))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })

	const linked = cli(['link', '--project-ref', projectRef], {
		profile: cliProfile,
		token: platformToken,
		workdir,
	})
	if (linked.status !== 0) {
		throw new Error(`link exited ${linked.status}:\n${linked.output}`)
	}
	const env = Object.fromEntries(
		Object.entries(process.env).filter(([name]) => !name.startsWith('SUPABASE_DB_')),
	)
	const options = { workdir, profile: cliProfile, token: platformToken, env }
	const deployed = cli(['functions', 'deploy', 'withshared', '--yes'], options)
	if (deployed.status !== 0) {
		throw new Error(`functions deploy exited ${deployed.status}:\n${deployed.output}`)
	}
	return options
}

// apiRequest calls the platform API with the suite's token.
export async function apiRequest(path: string, token = target().platformToken(), init: RequestInit = {}) {
	return await fetch(`${target().apiUrl}${path}`, {
		...init,
		headers: { Authorization: `Bearer ${token}`, ...init.headers },
		signal: AbortSignal.timeout(30000),
	})
}

// The answers the platform's key routes give, typed for what the tests read.
export type ApiKeyRow = {
	name: string
	api_key: string | null
	id: string
	type: 'legacy' | 'publishable' | 'secret'
	prefix: string | null
	secret_jwt_template?: { role?: string }
	inserted_at: string | null
	updated_at: string | null
}

export type SigningKeyRow = {
	id: string
	algorithm: 'EdDSA' | 'ES256' | 'RS256' | 'HS256'
	status: 'in_use' | 'previously_used' | 'revoked' | 'standby'
	public_jwk: null | {
		kty?: string
		crv?: string
		x?: string
		y?: string
		kid?: string
		alg?: string
		use?: string
		key_ops?: string[]
	}
	created_at: string
	updated_at: string
}

export async function apiKeys(): Promise<ApiKeyRow[]> {
	const ref = suiteContext().projectRef
	const response = await apiRequest(`/v1/projects/${ref}/api-keys?reveal=true`)
	const body = (await response.json()) as ApiKeyRow[] | { message?: string }
	if (!response.ok || !Array.isArray(body)) {
		throw new Error(`api-keys of ${ref} answered ${response.status}: ${JSON.stringify(body)}`)
	}
	return body
}

export async function signingKeys(): Promise<SigningKeyRow[]> {
	const ref = suiteContext().projectRef
	const response = await apiRequest(`/v1/projects/${ref}/config/auth/signing-keys`)
	const body = (await response.json()) as { keys?: SigningKeyRow[] } | { message?: string }
	if (!response.ok || body === null || !('keys' in body)) {
		throw new Error(`signing-keys of ${ref} answered ${response.status}: ${JSON.stringify(body)}`)
	}
	return body.keys ?? []
}
