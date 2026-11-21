// `functions deploy`, `list` and `delete` against a project created through the
// platform API, in both upload modes.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cli } from '../src/cli.ts'
import { sleep } from '../src/clients.ts'
import { createClient } from '@supabase/supabase-js'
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
	assert.deepEqual(lastJson(first.output).functions?.slice().sort(), ['withsecret', 'withshared', 'withsibling'],
		`the deploy did not report both functions:\n${first.output}`)

	const deployed = deployedFunctions(workdir, profile, token)
	assert.deepEqual([...deployed.keys()].sort(), ['withsecret', 'withshared', 'withsibling'], `functions list = ${[...deployed.keys()]}`)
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
	assert.deepEqual([...listed.keys()].sort(), ['withsecret', 'withshared'], `functions list after the delete = ${[...listed.keys()]}`)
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
	assert.equal(still.size, 3, `the project has ${still.size} functions after the refused deploy, want 3`)
})

// --- serving ----------------------------------------------------------------

// The functions answer on the project's URL under /functions/v1/, through
// supabase-js and through plain fetch with the publishable key.

// functionsFetch calls one function with fetch, with the publishable key as the
// apikey the way supabase-js sends it. A caller may override every header, and
// with the key switched off it sends no apikey at all, which is how the
// verify_jwt test reaches the runtime with no credentials.
async function functionsFetch(slug: string, headers?: Record<string, string>, withKey = true): Promise<Response> {
	const { projectUrl, publishableKey } = suiteContext()
	return await fetch(`${projectUrl}/functions/v1/${slug}`, {
		headers: { ...(withKey && publishableKey ? { apikey: publishableKey } : {}), ...headers },
		signal: AbortSignal.timeout(30000),
	})
}

// functionsClient calls one function with supabase-js the way an application
// would: no Authorization header, only the publishable key in apikey.
async function functionsInvoke(slug: string): Promise<string> {
	const { projectUrl, publishableKey } = suiteContext()
	const client = createClient(projectUrl, publishableKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
	const { data, error } = await client.functions.invoke(slug)
	if (error !== null) throw new Error(`functions.invoke(${slug}): ${error.message}`)
	return (data ?? '') as string
}

// untilTrue polls what a deploy takes to be served: the poll interval, a
// download, a worker. Deploys settle well inside ten seconds; the deadline
// covers a slow machine.
async function untilTrue(what: () => Promise<void>, deadlineMs: number, message: string): Promise<void> {
	const deadline = Date.now() + deadlineMs
	for (;;) {
		try {
			await what()
			return
		} catch (error) {
			if (Date.now() > deadline) {
				throw new Error(`${message} within ${deadlineMs / 1000}s: ${error instanceof Error ? error.message : String(error)}`)
			}
		}
		await sleep(1000)
	}
}

// withDeployedFunctions deploys both functions and hands the CLI options over.
async function withDeployedFunctions(tag: string) {
	const { workdir, profile, token } = linkedProject(tag)
	const options = aFunctionsCli(workdir, profile, token)
	const deployed = cli(['functions', 'deploy', '--yes'], options)
	assert.equal(deployed.status, 0, `functions deploy exited ${deployed.status}:\n${deployed.output}`)
	return { workdir, profile, token, options }
}

test('both functions answer after a bundled deploy, through supabase-js and fetch', async () => {
	await withDeployedFunctions('functions-serve')

	// One import comes from a sibling file, the other from ../_shared.
	await untilTrue(async () => {
		const viaClient = await functionsInvoke('withsibling')
		assert.equal(viaClient, 'the withsibling function answered through its sibling module',
			`functions.invoke(withsibling) answered ${JSON.stringify(viaClient)}`)
		const viaFetch = await (await functionsFetch('withshared', {
			Authorization: `Bearer ${(await keysOfSuite()).anonKey}`,
		})).text()
		assert.match(viaFetch, /hello withshared from the shared module/,
			`fetch(withshared) answered ${JSON.stringify(viaFetch)}`)
	}, 30000, 'the functions were not served after the deploy')
})

test('a --use-api redeploy of changed code is served without a restart', async () => {
	const { workdir, options } = await withDeployedFunctions('functions-redeploy')

	// Changed code, deployed through --use-api: the sources reach the same
	// function, the version moves, and the next request runs the new code.
	const file = join(workdir, functionsPath, '_shared', 'greeting.ts')
	writeFileSync(file, 'export function greeting(name: string): string {\n\treturn `redeployed ${name}`\n}\n')
	const deployed = cli(['functions', 'deploy', '--use-api', '--yes'], options)
	assert.equal(deployed.status, 0, `functions deploy --use-api exited ${deployed.status}:\n${deployed.output}`)

	await untilTrue(async () => {
		const answer = await (await functionsFetch('withshared', {
			Authorization: `Bearer ${(await keysOfSuite()).anonKey}`,
		})).text()
		assert.match(answer, /redeployed withshared/, `the redeploy is not served: ${JSON.stringify(answer)}`)
	}, 15000, 'the changed code was not served')
})

test('a secret set is visible to a function within seconds', async () => {
	const { options } = await withDeployedFunctions('functions-secret')

	const set = cli(['secrets', 'set', 'SEEN_BY_FUNCTION=a value from secrets set', '--yes'], options)
	assert.equal(set.status, 0, `secrets set exited ${set.status}:\n${set.output}`)

	// withsecret answers with the secret's value, so the poll proves the
	// value crossed from `secrets set` to the worker's environment.
	await untilTrue(async () => {
		const answer = (await functionsInvoke('withsecret')).trim()
		assert.equal(answer, 'a value from secrets set',
			`the function does not see the secret yet: ${JSON.stringify(answer)}`)
	}, 15000, 'the secret did not reach the function')
})

test('verify_jwt is honoured per function', async () => {
	await withDeployedFunctions('functions-jwt')

	// withsibling has verify_jwt = false in config.toml: it answers with no
	// headers at all. withshared keeps the default: the main service itself
	// refuses a request with no credentials, and the anon key, which is how the
	// CLI itself proves a caller, satisfies the check.
	const { anonKey } = await keysOfSuite()
	await untilTrue(async () => {
		const open = await functionsFetch('withsibling', undefined, false)
		assert.equal(open.status, 200, `withsibling with no credentials answered ${open.status}`)

		const refused = await functionsFetch('withshared', undefined, false)
		assert.equal(refused.status, 401, `withshared with no credentials answered ${refused.status}, want 401`)
		// The refusal has to be the main service's own, so a 401 that came from
		// anywhere in front of it does not pass.
		const refusal = (await refused.json()) as { code?: string; message?: string }
		assert.equal(refusal.code, 'UNAUTHORIZED_NO_AUTH_HEADER',
			`the 401 of withshared is another layer's: ${JSON.stringify(refusal)}`)
		assert.equal(refusal.message, 'Missing authorization header',
			`the 401 of withshared is another layer's: ${JSON.stringify(refusal)}`)

		const allowed = await functionsFetch('withshared', { Authorization: `Bearer ${anonKey}` }, false)
		assert.equal(allowed.status, 200, `withshared with the anon key answered ${allowed.status}, want 200`)
	}, 30000, 'verify_jwt was not honoured')
})

test('functions delete makes the function 404', async () => {
	const { options } = await withDeployedFunctions('functions-unserved')

	const deleted = cli(['functions', 'delete', 'withsibling', '--yes'], options)
	assert.equal(deleted.status, 0, `functions delete exited ${deleted.status}:\n${deleted.output}`)

	await untilTrue(async () => {
		const answer = await functionsFetch('withsibling')
		assert.equal(answer.status, 404, `the deleted function answered ${answer.status}, want 404`)
	}, 15000, 'the deleted function was still served')
})

// keysOfSuite reads the suite's own keys, the mandatorily revealed pair.
async function keysOfSuite(): Promise<{ anonKey: string }> {
	const { projectRef, platformToken } = suiteContext()
	const response = await fetch(`${target().apiUrl}/v1/projects/${projectRef}/api-keys?reveal=true`, {
		headers: { Authorization: `Bearer ${platformToken}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(response.status, 200, `api-keys answered ${response.status}`)
	const keys = (await response.json()) as { name: string; type: string; api_key: string | null }[]
	for (const key of keys) {
		if (key.type === 'legacy' && key.name === 'anon' && key.api_key !== null) {
			return { anonKey: key.api_key }
		}
	}
	throw new Error('no anon key in the api-keys answer')
}
