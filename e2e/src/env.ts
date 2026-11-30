// What the suite needs to talk to one project: the keys read back from the
// platform API, plus the addresses run.ts passes down.

import { dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

export const e2eRoot = dirname(dirname(fileURLToPath(import.meta.url)))
export const repoRoot = dirname(e2eRoot)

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

// siteOnlyProjectName is the project without a backend that no-backend.test.ts
// makes and console-no-backend.test.ts carries on and deletes.
export function siteOnlyProjectName(): string {
	return `${suiteContext().projectName} site only`
}
