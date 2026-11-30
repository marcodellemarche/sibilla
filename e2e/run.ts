// The end-to-end run: one project for the whole suite, created and deleted
// through the platform API, then the tests, then the project goes away again.

import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { existsSync, mkdtempSync, readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { ensureChromium } from './src/browser.ts'
import { sibillaPath } from './src/cli.ts'
import { createProject, deleteProject } from './src/project.ts'
import { e2eRoot, repoRoot } from './src/env.ts'
import { target } from './src/target.ts'

const keep = process.env.SIBILLA_E2E_KEEP === '1'

// SIBILLA_E2E_FILES=console-settings,console-studio runs those files only, in
// the order listed here: a run of the whole suite is the default, and a person
// working on one file should not wait for the rest.
const only = (process.env.SIBILLA_E2E_FILES ?? '').trim()

const allTestFiles = [
	'test/sibilla.test.ts',
	'test/https.test.ts',
	'test/console.test.ts',
	'test/console-app.test.ts',
	'test/studio.test.ts',
	'test/cli.test.ts',
	'test/console-studio.test.ts',
	'test/functions.test.ts',
	'test/keys.test.ts',
	'test/auth-config.test.ts',
	'test/auth-mail.test.ts',
	'test/mcp.test.ts',
	'test/secrets.test.ts',
	'test/router.test.ts',
	'test/api.test.ts',
	'test/auth.test.ts',
	'test/smtp-credentials.test.ts',
	'test/rest.test.ts',
	'test/storage.test.ts',
	'test/sites.test.ts',
	'test/sibilla-deploy.test.ts',
	'test/github-action.test.ts',
	'test/console-site.test.ts',
	'test/domains.test.ts',
	'test/no-backend.test.ts',
	'test/console-no-backend.test.ts',
	'test/apps.test.ts',
	'test/console-site-app.test.ts',
	'test/studio-frame.test.ts',
	'test/realtime.test.ts',
	'test/backups.test.ts',
	// Last: the first changes the project's sign-in addresses, the second makes projects of its own.
	'test/console-settings.test.ts',
	'test/console-exit.test.ts',
]

// The files that bring up projects of their own or change the platform for
// everyone. SIBILLA_E2E_CORE=1 (make e2e-core) leaves them out: the rest run on
// the suite's one project.
const ownProjects = [
	'test/console.test.ts',
	'test/domains.test.ts',
	'test/no-backend.test.ts',
	'test/console-no-backend.test.ts',
	'test/backups.test.ts',
	'test/console-exit.test.ts',
]
const core = process.env.SIBILLA_E2E_CORE === '1'

const testFiles = allTestFiles
	.filter((file) => only === '' || only.split(',').some((name) => file === `test/${name.trim()}.test.ts`))
	.filter((file) => !core || !ownProjects.includes(file))

function note(message: string): void {
	console.log(`   > ${message}`)
}

// buildCLI builds the sibilla CLI of this host, which every test drives. The
// official CLI it runs is the npm copy, so nothing is downloaded here.
function buildCLI(): void {
	const built = spawnSync('make', ['--no-print-directory', 'cli'], { cwd: repoRoot, encoding: 'utf8' })
	if (built.status !== 0) {
		throw new Error(`make cli exited ${built.status}:\n${built.stdout ?? ''}${built.stderr ?? ''}`)
	}
	if (!existsSync(sibillaPath)) throw new Error(`make cli wrote no binary at ${sibillaPath}`)
}

// everyFileRuns refuses a test file the list above does not name: it would never run.
function everyFileRuns(): void {
	const missing = readdirSync(join(e2eRoot, 'test'))
		.filter((file) => file.endsWith('.test.ts'))
		.map((file) => `test/${file}`)
		.filter((file) => !allTestFiles.includes(file))
	if (missing.length > 0) throw new Error(`run.ts does not name ${missing.join(', ')}`)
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

// fileResult is one file's run: whether it passed, and how many tests it ran.
type fileResult = { file: string; passed: boolean; tests: number; passedTests: number }

// runTests runs every file, in the order above, even after one fails, so a broken
// file hides no other. Each is its own `node --test` run because the runner sorts a
// list itself and the order matters. A signal stops at once.
async function runTests(env: NodeJS.ProcessEnv, stopped: () => boolean): Promise<number> {
	const results: fileResult[] = []
	for (const file of testFiles) {
		const result = await runFile(file, env)
		results.push(result)
		// A runner that gets a SIGTERM exits by itself, so its exit does not say it
		// was stopped.
		if (result.interrupted || stopped()) return 1
	}
	return summarise(results)
}

// runFile is one `node --test` run of one file, with its counts read from the
// spec reporter's own lines.
async function runFile(file: string, env: NodeJS.ProcessEnv): Promise<fileResult & { interrupted?: boolean }> {
	return await new Promise((resolve) => {
		const child = spawn(process.execPath, ['--test', '--test-reporter=spec', file], {
			cwd: e2eRoot,
			env,
			stdio: ['ignore', 'pipe', 'inherit'],
		})
		running = child
		let output = ''
		child.stdout?.on('data', (chunk: Buffer) => {
			output += chunk.toString()
			process.stdout.write(chunk)
		})
		// Not 'exit': the last lines, with the counts, can still be in the pipe.
		child.once('close', (exitCode, signal) => {
			running = null
			if (signal !== null) {
				console.error(`\nthe test runner was killed by ${signal}`)
				resolve({ file, passed: false, tests: 0, passedTests: 0, interrupted: true })
				return
			}
			const tests = countOf(output, /^\u2139 tests (\d+)$/m)
			const passedTests = countOf(output, /^\u2139 pass (\d+)$/m)
			resolve({ file, passed: exitCode === 0, tests, passedTests })
		})
	})
}

function countOf(output: string, pattern: RegExp): number {
	const match = pattern.exec(output)
	return match?.[1] === undefined ? 0 : Number(match[1])
}

// summarise is the one line a run ends with: which files failed, or that all of
// them passed, and how many tests ran and passed in all.
function summarise(results: fileResult[]): number {
	const failed = results.filter((result) => !result.passed).map((result) => result.file)
	const tests = results.reduce((sum, result) => sum + result.tests, 0)
	const passedTests = results.reduce((sum, result) => sum + result.passedTests, 0)
	console.log('')
	if (failed.length === 0) {
		console.log(`e2e: all ${results.length} files passed, ${passedTests} of ${tests} tests`)
		return 0
	}
	console.log(`e2e: ${failed.length} of ${results.length} files failed (${failed.join(', ')}), ${passedTests} of ${tests} tests passed`)
	return 1
}

let running: ChildProcess | null = null

async function main(): Promise<number> {
	everyFileRuns()
	const platform = target()
	const name = projectName()
	let ref: string | null = null
	let stopping = false

	// Returns false when the project could not be deleted, so the run fails even
	// if every test passed.
	const cleanup = async (): Promise<boolean> => {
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

	// The profile describes this target, so it is written for the run and not
	// kept in the repository.
	const profileDir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-profile-'))
	let status = 1
	try {
		buildCLI()
		ensureChromium()
		console.log(`target: ${platform.name} (${platform.apiUrl})`)
		console.log(`creating project ${name} through the platform API`)
		const keys = await createProject(name)
		ref = keys.projectRef
		note(`url: ${keys.projectUrl}`)
		note(`console: ${platform.consoleUrl}`)

		note(`database on ${platform.databaseHost(ref)}:${platform.databasePort}`)

		const env: NodeJS.ProcessEnv = {
			...process.env,
			SIBILLA_E2E_PROJECT: name,
			SIBILLA_E2E_PROJECT_REF: keys.projectRef,
			SIBILLA_E2E_PROJECT_URL: keys.projectUrl,
			SIBILLA_E2E_PUBLISHABLE_KEY: keys.publishableKey,
			SIBILLA_E2E_SECRET_KEY: keys.secretKey,
			SIBILLA_E2E_DB_HOST: platform.databaseHost(ref),
			SIBILLA_E2E_DB_PORT: String(platform.databasePort),
			SIBILLA_E2E_MAILPIT_API: platform.mailpitApi,
			SIBILLA_E2E_PLATFORM_TOKEN: platform.platformToken(),
			SIBILLA_E2E_CLI_PROFILE: platform.cliProfile(profileDir),
		}

		console.log('')
		status = await runTests(env, () => stopping)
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

// Node reads NODE_EXTRA_CA_CERTS only when it starts, so a run that does not
// trust the target's CA yet starts itself again with it; the test runner, the
// CLI and the MCP server inherit it from there.
function rerunTrustingTheCA(): Promise<number> | null {
	const ca = target().caCertPath()
	if (process.env.NODE_EXTRA_CA_CERTS === ca) return null
	if (!existsSync(ca)) throw new Error(`no CA at ${ca}: is the ${target().name} platform up?`)
	return new Promise((resolve) => {
		const child = spawn(process.execPath, process.argv.slice(1), {
			env: { ...process.env, NODE_EXTRA_CA_CERTS: ca },
			stdio: 'inherit',
		})
		const forward = (signal: NodeJS.Signals): void => {
			child.kill(signal)
		}
		process.on('SIGINT', forward)
		process.on('SIGTERM', forward)
		child.once('exit', (code) => resolve(code ?? 1))
	})
}

;(rerunTrustingTheCA() ?? main()).then(
	(status) => process.exit(status),
	(error: unknown) => {
		console.error(`\nFAIL e2e: ${error instanceof Error ? error.message : String(error)}`)
		process.exit(1)
	},
)
