// The sibilla CLI the suite drives, signed in per token into a private
// configuration directory, with SIBILLA_SUPABASE_CLI at the npm copy of the
// official CLI so no run downloads one.

import { spawnSync } from 'node:child_process'
import { chmodSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { e2eRoot, repoRoot, suiteContext } from './env.ts'
import { target } from './target.ts'

export type CliResult = { status: number | null; stdout: string; stderr: string; output: string }

export const sibillaPath = join(repoRoot, '.cache', 'bin', 'sibilla')

// officialCLIPath is the copy of the official CLI the npm package carries, which
// the suite hands to sibilla so nothing is ever downloaded.
export function officialCLIPath(): string {
	const platform = process.platform === 'darwin' ? 'darwin' : 'linux'
	const arch = process.arch === 'arm64' ? 'arm64' : 'x64'
	return join(e2eRoot, 'node_modules', '@supabase', `cli-${platform}-${arch}`, 'bin', 'supabase')
}

export type CliOptions = {
	workdir?: string
	token?: string
	env?: NodeJS.ProcessEnv
}

// signedIn is one private configuration directory of the suite.
export type SignedIn = { dir: string; token: string }

const signedInByToken = new Map<string, SignedIn>()

// signedInFor signs in once per token. The configuration directories go away
// with cleanupSignIns, which run.ts calls at the end.
export function signedInFor(token: string): SignedIn {
	const kept = signedInByToken.get(token)
	if (kept !== undefined) return kept

	const dir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-config-'))
	chmodSync(dir, 0o700)
	const result = sibilla(['login', '--address', target().platformAddress, '--token-stdin', '--ca', target().caCertPath()], {
		signedIn: { dir, token },
		stdin: `${token}\n`,
	})
	if (result.status !== 0) {
		rmSync(dir, { recursive: true, force: true })
		throw new Error(`sibilla login exited ${result.status}:\n${result.output}`)
	}
	const signedIn = { dir, token }
	signedInByToken.set(token, signedIn)
	return signedIn
}

// login signs in into a directory of its own, which is what a test of the
// configuration's files needs.
export function login(token: string): SignedIn {
	const dir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-own-config-'))
	chmodSync(dir, 0o700)
	const result = sibilla(['login', '--address', target().platformAddress, '--token-stdin', '--ca', target().caCertPath()], {
		signedIn: { dir, token },
		stdin: `${token}\n`,
	})
	if (result.status !== 0) {
		rmSync(dir, { recursive: true, force: true })
		throw new Error(`sibilla login exited ${result.status}:\n${result.output}`)
	}
	const signedIn = { dir, token }
	signedInByToken.set(dir, signedIn)
	return signedIn
}

export function cleanupSignIns(): void {
	for (const signedIn of signedInByToken.values()) {
		rmSync(signedIn.dir, { recursive: true, force: true })
	}
	signedInByToken.clear()
}

// cliEnv is the environment the CLI runs with: the suite's own, with the pinned
// official CLI, and without a configuration directory of the caller.
function cliEnv(env: NodeJS.ProcessEnv | undefined): NodeJS.ProcessEnv {
	const base: NodeJS.ProcessEnv = { ...(env ?? process.env) }
	delete base.SIBILLA_CONFIG_DIR
	return {
		...base,
		SIBILLA_SUPABASE_CLI: officialCLIPath(),
		SUPABASE_TELEMETRY_DISABLED: '1',
		DO_NOT_TRACK: '1',
		SUPABASE_NO_UPDATE_NOTIFIER: '1',
	}
}

export type SibillaOptions = CliOptions & {
	// signedIn runs the command against another configuration directory, which
	// is what the tests of the configuration itself need.
	signedIn?: SignedIn
	// stdin is what the command reads, for --token-stdin.
	stdin?: string
	// path runs another binary, so a test can break one on purpose.
	path?: string
}

// sibilla runs the CLI with the arguments and hands back both streams, which is
// what a test that checks "stdout is empty" needs.
export function sibilla(args: string[], options: SibillaOptions = {}): CliResult {
	const env = cliEnv(options.env)
	if (options.signedIn !== undefined) env.SIBILLA_CONFIG_DIR = options.signedIn.dir
	const result = spawnSync(options.path ?? sibillaPath, args, {
		cwd: options.workdir ?? e2eRoot,
		encoding: 'utf8',
		env,
		input: options.stdin,
	})
	return {
		status: result.status,
		stdout: result.stdout ?? '',
		stderr: result.stderr ?? '',
		output: `${result.stdout ?? ''}${result.stderr ?? ''}`,
	}
}

// cli runs one command of the official CLI through sibilla, signed in with the
// given token. --agent yes keeps the machine-readable output on stdout, which the
// CLI drops inside CI otherwise.
export function cli(args: string[], options: SibillaOptions = {}): CliResult {
	const signedIn = signedInFor(options.token ?? target().platformToken())
	const allArgs = [...args, '--agent', 'yes']
	if (options.workdir !== undefined) allArgs.push('--workdir', options.workdir)
	return sibilla(allArgs, { ...options, signedIn })
}

// officialCli runs the official CLI itself, with the profile run.ts writes and
// the token in its environment: the way a person who does not use sibilla does
// it, which the suite keeps proving.
export function officialCli(args: string[], options: CliOptions = {}): CliResult {
	const env: NodeJS.ProcessEnv = {
		...(options.env ?? process.env),
		SUPABASE_TELEMETRY_DISABLED: '1',
		DO_NOT_TRACK: '1',
		SUPABASE_NO_UPDATE_NOTIFIER: '1',
	}
	delete env.SIBILLA_SUPABASE_CLI
	delete env.SIBILLA_CONFIG_DIR
	if (options.token !== undefined) env.SUPABASE_ACCESS_TOKEN = options.token
	env.SUPABASE_PROFILE = suiteContext().cliProfile
	const allArgs = [...args, '--agent', 'yes', '--profile', env.SUPABASE_PROFILE]
	if (options.workdir !== undefined) allArgs.push('--workdir', options.workdir)
	const result = spawnSync(officialCLIPath(), allArgs, {
		cwd: options.workdir ?? e2eRoot,
		encoding: 'utf8',
		env,
	})
	return {
		status: result.status,
		stdout: result.stdout ?? '',
		stderr: result.stderr ?? '',
		output: `${result.stdout ?? ''}${result.stderr ?? ''}`,
	}
}

// dbEnv is the suite's environment with no database password in it, whatever a
// developer's shell carries: the CLI has to mint a login role, which is the whole
// point of that route.
export function dbEnv(): NodeJS.ProcessEnv {
	return Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('SUPABASE_DB_')))
}

// lastJsonLine is the JSON document among the CLI's log lines.
export function lastJsonLine(output: string): unknown {
	const lines = output.split('\n').filter((line) => line.trim().startsWith('{'))
	const last = lines.at(-1)
	if (last === undefined) throw new Error(`no JSON line in the CLI output:\n${output}`)
	return JSON.parse(last) as unknown
}

// readLinkFile reads one of the version files link writes under supabase/.temp.
export function readLinkFile(workdir: string, name: string): string {
	return readFileSync(join(workdir, 'supabase', '.temp', name), 'utf8').trimEnd()
}
