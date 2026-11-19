// The `supabase` CLI, run from the e2e package so the version is the pinned one
// in package.json and nothing global is needed.

import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { e2eRoot } from './env.ts'

export type CliResult = { status: number | null; output: string }

const cliEntry = join(e2eRoot, 'node_modules', 'supabase', 'dist', 'supabase.js')

// --agent yes keeps the machine-readable output on stdout, which the CLI drops
// inside CI otherwise.
export type CliOptions = {
	workdir?: string
	token?: string
	profile?: string
	env?: NodeJS.ProcessEnv
}

export function cli(args: string[], options: CliOptions = {}): CliResult {
	const allArgs = [...args, '--agent', 'yes']
	if (options.profile !== undefined) allArgs.push('--profile', options.profile)
	if (options.workdir !== undefined) allArgs.push('--workdir', options.workdir)
	const env: NodeJS.ProcessEnv = {
		...(options.env ?? process.env),
		SUPABASE_TELEMETRY_DISABLED: '1',
		DO_NOT_TRACK: '1',
		SUPABASE_NO_UPDATE_NOTIFIER: '1',
	}
	if (options.token !== undefined) env.SUPABASE_ACCESS_TOKEN = options.token
	if (options.profile !== undefined) env.SUPABASE_PROFILE = options.profile
	const result = spawnSync(process.execPath, [cliEntry, ...allArgs], {
		cwd: options.workdir ?? e2eRoot,
		encoding: 'utf8',
		env,
	})
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

// db push and migration list print one JSON line among their log lines.
export function lastJsonLine(output: string): unknown {
	const lines = output.split('\n').filter((line) => line.trim().startsWith('{'))
	const last = lines.at(-1)
	if (last === undefined) throw new Error(`no JSON line in the CLI output:\n${output}`)
	return JSON.parse(last) as unknown
}

// The version files link writes under supabase/.temp in the working directory.
export function readLinkFile(workdir: string, name: string): string {
	return readFileSync(join(workdir, 'supabase', '.temp', name), 'utf8').trimEnd()
}
