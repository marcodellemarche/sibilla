// The `supabase` CLI, run from the e2e package so the version is the pinned one
// in package.json and nothing global is needed.

import { spawnSync } from 'node:child_process'
import { join } from 'node:path'
import { e2eRoot } from './env.ts'

export type CliResult = { status: number | null; output: string }

const cliEntry = join(e2eRoot, 'node_modules', 'supabase', 'dist', 'supabase.js')

// --workdir pins the supabase/ folder to this package; --agent yes keeps the
// machine-readable output on stdout, which the CLI drops inside CI otherwise.
export function cli(args: string[]): CliResult {
	const result = spawnSync(process.execPath, [cliEntry, ...args, '--agent', 'yes', '--workdir', e2eRoot], {
		cwd: e2eRoot,
		encoding: 'utf8',
		env: {
			...process.env,
			SUPABASE_TELEMETRY_DISABLED: '1',
			DO_NOT_TRACK: '1',
			SUPABASE_NO_UPDATE_NOTIFIER: '1',
		},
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
