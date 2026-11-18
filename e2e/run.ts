// The end-to-end run: one project for the whole suite, a port-forward to its
// Postgres for the CLI, then the tests, then the project goes away again.

import { spawn } from 'node:child_process'
import { createProject, databaseUrl, deleteProject, startPortForward, type PortForward } from './src/project.ts'
import { e2eRoot, mailpitApi, readProjectKeys } from './src/env.ts'

const keep = process.env.SIBILLA_E2E_KEEP === '1'

const testFiles = [
	'test/cli.test.ts',
	'test/auth.test.ts',
	'test/rest.test.ts',
	'test/storage.test.ts',
	'test/realtime.test.ts',
]

function note(message: string): void {
	console.log(`   > ${message}`)
}

function projectName(): string {
	const now = new Date()
	const stamp = [
		now.getFullYear(),
		String(now.getMonth() + 1).padStart(2, '0'),
		String(now.getDate()).padStart(2, '0'),
		String(now.getHours()).padStart(2, '0'),
		String(now.getMinutes()).padStart(2, '0'),
		String(now.getSeconds()).padStart(2, '0'),
	].join('')
	return `e2e-${stamp}-${process.pid}`
}

function runTests(env: NodeJS.ProcessEnv): Promise<number> {
	return new Promise((resolve) => {
		const child = spawn(
			process.execPath,
			['--test', '--test-concurrency=1', '--test-reporter=spec', ...testFiles],
			{ cwd: e2eRoot, env, stdio: 'inherit' },
		)
		child.once('exit', (code, signal) => {
			if (signal !== null) {
				console.error(`the test runner was killed by ${signal}`)
				resolve(1)
				return
			}
			resolve(code ?? 1)
		})
	})
}

async function main(): Promise<number> {
	const name = projectName()
	let forward: PortForward | null = null
	let created = false
	let interrupted = false

	const cleanup = (): void => {
		if (forward !== null) {
			forward.stop()
			forward = null
		}
		if (!created) return
		if (keep) {
			console.log(`\nSIBILLA_E2E_KEEP=1: project ${name} kept, delete it with: make env-project-delete NAME=${name}`)
			return
		}
		try {
			deleteProject(name)
			console.log(`project ${name} deleted`)
		} catch (error) {
			console.error(`cannot delete project ${name}: ${error instanceof Error ? error.message : String(error)}`)
			interrupted = true
		}
	}

	const onSignal = (signal: NodeJS.Signals): void => {
		console.log(`\n${signal}: stopping the suite`)
		cleanup()
		process.exit(130)
	}
	process.once('SIGINT', onSignal)
	process.once('SIGTERM', onSignal)

	try {
		console.log(`creating project ${name}`)
		createProject(name)
		created = true
		const keys = readProjectKeys(name)
		note(`url: ${keys.projectUrl}`)

		forward = await startPortForward(name)
		note(`port-forward to Postgres on 127.0.0.1:${forward.localPort}`)

		const env: NodeJS.ProcessEnv = {
			...process.env,
			SIBILLA_E2E_PROJECT: name,
			SIBILLA_E2E_PROJECT_URL: keys.projectUrl,
			SIBILLA_E2E_PUBLISHABLE_KEY: keys.publishableKey,
			SIBILLA_E2E_SECRET_KEY: keys.secretKey,
			SIBILLA_E2E_DB_URL: databaseUrl(keys, forward.localPort),
			SIBILLA_E2E_MAILPIT_API: mailpitApi,
		}

		console.log('')
		const status = await runTests(env)
		return interrupted ? 1 : status
	} finally {
		process.off('SIGINT', onSignal)
		process.off('SIGTERM', onSignal)
		cleanup()
	}
}

main().then(
	(status) => process.exit(status),
	(error: unknown) => {
		console.error(`\nFAIL e2e: ${error instanceof Error ? error.message : String(error)}`)
		process.exit(1)
	},
)
