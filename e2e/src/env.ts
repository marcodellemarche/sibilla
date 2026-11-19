// What the suite needs to talk to one project: the keys read back from the
// platform API, plus the addresses run.ts passes down.

import { readFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

export const e2eRoot = dirname(dirname(fileURLToPath(import.meta.url)))
export const repoRoot = dirname(e2eRoot)

export const cacheDir = join(repoRoot, '.cache', 'local-env')
export const kubeconfigPath = join(cacheDir, 'kubeconfig')
export const mailpitApi = 'http://mail.sibilla.localhost:18000/api/v1'
export const cliProfile = join(repoRoot, 'deploy', 'dev', 'cli-profile.yaml')

// The platform's 5432 router, which scripts/env.sh maps to the host.
export const databasePort = Number(process.env.SIBILLA_E2E_ROUTER_PORT ?? 5432)

// The server name the router routes by, which is also the one on the project's
// certificate.
export function databaseHost(ref: string): string {
	return `db.${ref}.sibilla.localhost`
}

// The platform API's own URL, which the suite calls directly for the routes the
// CLI does not exercise.
export const apiUrl = 'http://api.sibilla.localhost:18000'

// The token the fixture talks to the platform API with, from env-bootstrap.
export function platformToken(): string {
	const file = join(cacheDir, 'platform-token')
	try {
		return readFileSync(file, 'utf8').trim()
	} catch {
		console.log('   > no platform token, running make env-bootstrap')
		const result = spawnSync('make', ['--no-print-directory', 'env-bootstrap'], {
			cwd: repoRoot,
			encoding: 'utf8',
			env: { ...process.env, EMAIL: 'sibilla-e2e@sibilla.localhost' },
		})
		if (result.status !== 0) {
			throw new Error(`make env-bootstrap exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		return readFileSync(file, 'utf8').trim()
	}
}

export type ProjectKeys = {
	projectRef: string
	projectName: string
	publishableKey: string
	secretKey: string
	projectUrl: string
}

export type SuiteContext = {
	projectName: string
	projectRef: string
	projectUrl: string
	publishableKey: string
	secretKey: string
	dbHost: string
	dbPort: number
	mailpitApi: string
	platformToken: string
	cliProfile: string
}

// run.ts exports this before the test files load.
export function suiteContext(): SuiteContext {
	const read = (name: string): string => {
		const value = process.env[name]
		if (!value) throw new Error(`${name} is not set: the suite is meant to run through make e2e`)
		return value
	}
	return {
		projectName: read('SIBILLA_E2E_PROJECT'),
		projectRef: read('SIBILLA_E2E_PROJECT_REF'),
		projectUrl: read('SIBILLA_E2E_PROJECT_URL'),
		publishableKey: read('SIBILLA_E2E_PUBLISHABLE_KEY'),
		secretKey: read('SIBILLA_E2E_SECRET_KEY'),
		dbHost: read('SIBILLA_E2E_DB_HOST'),
		dbPort: Number(read('SIBILLA_E2E_DB_PORT')),
		mailpitApi: read('SIBILLA_E2E_MAILPIT_API'),
		platformToken: read('SIBILLA_E2E_PLATFORM_TOKEN'),
		cliProfile: read('SIBILLA_E2E_CLI_PROFILE'),
	}
}
