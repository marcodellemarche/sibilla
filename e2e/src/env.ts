// What the suite needs to talk to one project: read from the keys file that
// `make env-project-create` writes, plus the addresses run.ts passes down.

import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

export const e2eRoot = dirname(dirname(fileURLToPath(import.meta.url)))
export const repoRoot = dirname(e2eRoot)

export const cacheDir = join(repoRoot, '.cache', 'local-env')
export const kubeconfigPath = join(cacheDir, 'kubeconfig')
export const mailpitApi = 'http://mail.sibilla.localhost:18000/api/v1'

export type ProjectKeys = {
	projectUrl: string
	publishableKey: string
	secretKey: string
	jwtSecret: string
	dbPassword: string
}

export function keysFile(projectName: string): string {
	return join(cacheDir, `project-${projectName}.env`)
}

export function readProjectKeys(projectName: string): ProjectKeys {
	const text = readFileSync(keysFile(projectName), 'utf8')
	const values = new Map<string, string>()
	for (const line of text.split('\n')) {
		const at = line.indexOf('=')
		if (at > 0) values.set(line.slice(0, at), line.slice(at + 1))
	}
	const required = (key: string): string => {
		const value = values.get(key)
		if (!value) throw new Error(`the keys file of project ${projectName} has no ${key}`)
		return value
	}
	return {
		projectUrl: required('PROJECT_URL'),
		publishableKey: required('PUBLISHABLE_KEY'),
		secretKey: required('SECRET_KEY'),
		jwtSecret: required('JWT_SECRET'),
		dbPassword: required('DB_PASSWORD'),
	}
}

export type SuiteContext = {
	projectName: string
	projectUrl: string
	publishableKey: string
	secretKey: string
	dbUrl: string
	mailpitApi: string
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
		projectUrl: read('SIBILLA_E2E_PROJECT_URL'),
		publishableKey: read('SIBILLA_E2E_PUBLISHABLE_KEY'),
		secretKey: read('SIBILLA_E2E_SECRET_KEY'),
		dbUrl: read('SIBILLA_E2E_DB_URL'),
		mailpitApi: read('SIBILLA_E2E_MAILPIT_API'),
	}
}
