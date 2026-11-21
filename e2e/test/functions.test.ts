// `functions deploy`, `list` and `delete` against a project created through the
// platform API, in both upload modes.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

type FunctionRow = {
	id?: string
	slug?: string
	name?: string
	status?: string
	version?: number
	ezbr_sha256?: string
}

type ListOutput = { functions?: FunctionRow[] }
type DeployOutput = { functions?: string[]; message?: string }

const functionsPath = 'supabase/functions'

// linkedProject is a throwaway copy of e2e/supabase linked to the suite's
// project: link writes supabase/.temp, which must never land in the repository.
function linkedProject(prefix: string): { workdir: string; profile: string; token: string } {
	const { projectRef, platformToken, cliProfile } = suiteContext()
	const workdir = mkdtempSync(join(tmpdir(), `sibilla-cli-${prefix}-`))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })

	const linked = cli(['link', '--project-ref', projectRef], {
		profile: cliProfile,
		token: platformToken,
		workdir,
	})
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	return { workdir, profile: cliProfile, token: platformToken }
}

// lastJson is the JSON line the CLI prints for the machine, whatever it logged
// before it.
function lastJson(output: string): DeployOutput {
	const line = output.split('\n').filter((entry) => entry.trim().startsWith('{')).at(-1)
	assert.ok(line !== undefined, `no JSON line in the CLI output:\n${output}`)
	return JSON.parse(line) as DeployOutput
}

// deployedFunctions is what `functions list` reports, by slug.
function deployedFunctions(workdir: string, profile: string, token: string): Map<string, FunctionRow> {
	const listed = cli(['functions', 'list'], { workdir, profile, token })
	assert.equal(listed.status, 0, `functions list exited ${listed.status}:\n${listed.output}`)
	const json = listed.output
		.split('\n')
		.filter((line) => line.trim().startsWith('{'))
		.at(-1)
	assert.ok(json !== undefined, `no JSON line in the functions list output:\n${listed.output}`)
	const parsed = JSON.parse(json) as ListOutput
	const bySlug = new Map<string, FunctionRow>()
	for (const row of parsed.functions ?? []) {
		if (row.slug === undefined) continue
		bySlug.set(row.slug, row)
	}
	return bySlug
}

// versionsOf is the version of each function, by slug: what a deploy that
// changed something moves and a deploy that changed nothing leaves alone.
function versionsOf(functions: Map<string, FunctionRow>): Map<string, number> {
	const versions = new Map<string, number>()
	for (const [slug, row] of functions) versions.set(slug, row.version ?? 0)
	return versions
}

// aFunctionsCli returns the CLI options of the throwaway project, with no
// database password anywhere: the functions routes need none.
function aFunctionsCli(workdir: string, profile: string, token: string) {
	return {
		workdir,
		profile,
		token,
		env: Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('SUPABASE_DB_'))),
	}
}

test('the CLI deploys both functions in the default mode, and a second deploy uploads nothing', () => {
	const { workdir, profile, token } = linkedProject('functions-bundle')
	const options = aFunctionsCli(workdir, profile, token)

	const first = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(first.status, 0, `functions deploy exited ${first.status}:\n${first.output}`)
	assert.deepEqual(lastJson(first.output).functions?.slice().sort(), ['withshared', 'withsibling'],
		`the deploy did not report both functions:\n${first.output}`)

	const deployed = deployedFunctions(workdir, profile, token)
	assert.deepEqual([...deployed.keys()].sort(), ['withshared', 'withsibling'], `functions list = ${[...deployed.keys()]}`)
	const firstVersions = versionsOf(deployed)
	for (const [slug, version] of firstVersions) {
		assert.ok(version >= 1, `${slug} is at version ${version} after a deploy`)
	}

	// The second deploy of unchanged code: the CLI compares the digest of the
	// bundle it just built with the one the list reports, and uploads nothing.
	const second = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(second.status, 0, `the second functions deploy exited ${second.status}:\n${second.output}`)
	assert.deepEqual(versionsOf(deployedFunctions(workdir, profile, token)), firstVersions,
		`the second deploy of unchanged code moved a version:\n${second.output}`)

	// That comparison is only possible because the list echoes the digest.
	for (const [slug, row] of deployed) {
		assert.ok(
			row.ezbr_sha256 !== undefined && /^[0-9a-f]{64}$/.test(row.ezbr_sha256),
			`functions list does not echo a SHA-256 for ${slug}: ${JSON.stringify(row)}`,
		)
	}
})

test('the CLI deploys with --use-api and the versions move', () => {
	const { workdir, profile, token } = linkedProject('functions-api')
	const options = aFunctionsCli(workdir, profile, token)

	// The default mode first, so the --use-api deploy is a redeploy of the same
	// functions in the other shape.
	const bundled = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(bundled.status, 0, `functions deploy exited ${bundled.status}:\n${bundled.output}`)
	const before = versionsOf(deployedFunctions(workdir, profile, token))

	const api = cli(['functions', 'deploy', '--use-api', '--yes'], options)
	assert.equal(api.status, 0, `functions deploy --use-api exited ${api.status}:\n${api.output}`)

	const after = versionsOf(deployedFunctions(workdir, profile, token))
	for (const [slug, version] of before) {
		assert.equal(after.get(slug), version + 1, `${slug} is at ${after.get(slug)} after --use-api, want ${version + 1}`)
	}
})

test('the CLI deploys one changed function and only its version moves', () => {
	const { workdir, profile, token } = linkedProject('functions-one')
	const options = aFunctionsCli(workdir, profile, token)

	const first = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(first.status, 0, `functions deploy exited ${first.status}:\n${first.output}`)
	const before = versionsOf(deployedFunctions(workdir, profile, token))

	// A change inside the shared module, which only the function importing it
	// bundles: the other function is untouched.
	const shared = join(workdir, functionsPath, '_shared', 'greeting.ts')
	writeFileSync(shared, `${readFileSync(shared, 'utf8')}\n// changed by the suite\n`)

	const one = cli(['functions', 'deploy', 'withshared', '--yes'], options)
	assert.equal(one.status, 0, `functions deploy withshared exited ${one.status}:\n${one.output}`)

	const after = versionsOf(deployedFunctions(workdir, profile, token))
	assert.equal(after.get('withshared'), (before.get('withshared') ?? 0) + 1,
		`withshared is at ${after.get('withshared')}, want one version more`)
	assert.equal(after.get('withsibling'), before.get('withsibling'),
		`withsibling moved to ${after.get('withsibling')} although it was not deployed`)
})

test('the CLI deletes a function and the list no longer shows it', () => {
	const { workdir, profile, token } = linkedProject('functions-delete')
	const options = aFunctionsCli(workdir, profile, token)

	const deployed = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)

	const deleted = cli(['functions', 'delete', 'withsibling', '--yes'], options)
	assert.equal(deleted.status, 0, `functions delete exited ${deleted.status}:\n${deleted.output}`)

	const listed = deployedFunctions(workdir, profile, token)
	assert.deepEqual([...listed.keys()], ['withshared'], `functions list after the delete = ${[...listed.keys()]}`)
})

test('another organization cannot list or deploy the project\'s functions', async () => {
	const { workdir, profile, token } = linkedProject('functions-outsider')
	const options = aFunctionsCli(workdir, profile, token)

	const deployed = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)

	// A user of another organization, made the way the Studio tests make one: the
	// suite's own user and its cached files stay as they were.
	const outsider = target().bootstrapUser({
		email: `functions-outsider-${Date.now()}@${target().domain}`,
		orgSlug: 'functions-outsider',
		orgName: 'Functions Outsider',
	})
	assert.notEqual(outsider, '', 'the outsider bootstrap printed no token')

	const { projectRef } = suiteContext()
	const listed = await fetch(`${target().apiUrl}/v1/projects/${projectRef}/functions`, {
		headers: { Authorization: `Bearer ${outsider}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(listed.status, 404, `an outsider listing the functions got ${listed.status}, want 404`)

	// And the CLI with that token cannot deploy either: the list it reads first is
	// refused with the same 404.
	const refused = cli(['functions', 'deploy', '--yes'], { ...options, token: outsider })
	assert.notEqual(refused.status, 0, `a deploy with another organization's token exited 0:\n${refused.output}`)
	assert.match(refused.output, /unexpected list functions status 404/,
		`a deploy with another organization's token failed for another reason:\n${refused.output}`)

	// The project's own functions are still there and untouched.
	const still = versionsOf(deployedFunctions(workdir, profile, token))
	assert.equal(still.size, 2, `the project has ${still.size} functions after the refused deploy, want 2`)
})
