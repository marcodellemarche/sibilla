// The end-to-end run: one project for the whole suite, created and deleted
// through the platform API, a port-forward to its Postgres for the CLI, then
// the tests, then the project goes away again.

import { spawn, type ChildProcess } from 'node:child_process'
import { createProject, databaseUrl, deleteProject, startPortForward, type PortForward } from './src/project.ts'
import { cliProfile, e2eRoot, mailpitApi, platformToken as readPlatformToken } from './src/env.ts'

const keep = process.env.SIBILLA_E2E_KEEP === '1'

const testFiles = [
	'test/cli.test.ts',
	'test/api.test.ts',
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
		running = child
		child.once('exit', (code, signal) => {
			running = null
			if (signal !== null) {
				console.error(`the test runner was killed by ${signal}`)
				resolve(1)
				return
			}
			resolve(code ?? 1)
		})
	})
}

let running: ChildProcess | null = null

async function main(): Promise<number> {
	const name = projectName()
	let forward: PortForward | null = null
	let ref: string | null = null
	let stopping = false

	// Returns false when the project could not be deleted, so the run fails even
	// if every test passed.
	const cleanup = async (): Promise<boolean> => {
		if (forward !== null) {
			forward.stop()
			forward = null
		}
		if (ref === null) return true
		if (keep) {
			console.log(`\nSIBILLA_E2E_KEEP=1: project ${name} kept, delete it with: make env-project-delete NAME=${ref}`)
			return true
		}
		try {
			await deleteProject(ref)
			console.log(`project ${name} (${ref}) deleted`)
			return true
		} catch (error: unknown) {
			console.error(`cannot delete project ${ref}: ${error instanceof Error ? error.message : String(error)}`)
			return false
		}
	}

	// Not `once`: a second Ctrl-C while the project is being deleted would kill
	// the process in the middle of the cleanup.
	let cleaning = false
	const onSignal = (signal: NodeJS.Signals): void => {
		if (stopping) return
		stopping = true
		console.log(`\n${signal}: stopping the suite`)
		if (running !== null) running.kill('SIGTERM')
		void cleanup().then(() => process.exit(130))
	}
	process.on('SIGINT', onSignal)
	process.on('SIGTERM', onSignal)

	let status = 1
	try {
		console.log(`creating project ${name} through the platform API`)
		const keys = await createProject(name)
		ref = keys.projectRef
		note(`url: ${keys.projectUrl}`)

		forward = await startPortForward(ref)
		note(`port-forward to Postgres on 127.0.0.1:${forward.localPort}`)

		const env: NodeJS.ProcessEnv = {
			...process.env,
			SIBILLA_E2E_PROJECT: name,
			SIBILLA_E2E_PROJECT_REF: keys.projectRef,
			SIBILLA_E2E_PROJECT_URL: keys.projectUrl,
			SIBILLA_E2E_PUBLISHABLE_KEY: keys.publishableKey,
			SIBILLA_E2E_SECRET_KEY: keys.secretKey,
			SIBILLA_E2E_DB_URL: databaseUrl(keys, forward.localPort),
			SIBILLA_E2E_MAILPIT_API: mailpitApi,
			SIBILLA_E2E_PLATFORM_TOKEN: readPlatformToken(),
			SIBILLA_E2E_CLI_PROFILE: cliProfile,
		}

		console.log('')
		status = await runTests(env)
	} finally {
		process.off('SIGINT', onSignal)
		process.off('SIGTERM', onSignal)
		if (!stopping && !cleaning) {
			cleaning = true
			if (!(await cleanup())) status = 1
		}
	}
	return status
}

main().then(
	(status) => process.exit(status),
	(error: unknown) => {
		console.error(`\nFAIL e2e: ${error instanceof Error ? error.message : String(error)}`)
		process.exit(1)
	},
)
