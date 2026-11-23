// The sibilla CLI itself: login, whoami, the project table, link by name, the
// pass-through to the official CLI and the rules around it.

import assert from 'node:assert/strict'
import { cpSync, mkdtempSync, readdirSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { cleanupSignIns, cli, login, officialCli, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const { projectName, projectRef, platformToken } = suiteContext()

test.after(() => cleanupSignIns())

type ProjectsJson = { name: string; ref: string; status: string; url: string }[]

// aConfiguration is a private configuration directory of the test's own.
function aConfiguration(): string {
	return mkdtempSync(join(tmpdir(), 'sibilla-e2e-own-config-'))
}

test('login with a wrong token exits 1, writes nothing and prints nothing on stdout', () => {
	const dir = aConfiguration()
	const wrong = `sbp_${'c'.repeat(40)}`
	const result = sibilla(['login', '--address', target().platformAddress, '--token-stdin', '--ca', target().caCertPath()], {
		signedIn: { dir, token: wrong },
		stdin: `${wrong}\n`,
	})
	assert.equal(result.status, 1, `login with a wrong token exited ${result.status}:\n${result.output}`)
	assert.equal(result.stdout, '', `login with a wrong token wrote on stdout:\n${result.stdout}`)
	assert.match(result.stderr, /refused the access token/, `the failure is not the platform refusing:\n${result.stderr}`)
	assert.match(result.stderr, /access-tokens/, `the hint does not point at the console:\n${result.stderr}`)
	assert.deepEqual(readdirSync(dir), [], `a failed login wrote ${readdirSync(dir).join(', ')}`)
})

test('login with the right token writes a private configuration and whoami reads it back', () => {
	const signedIn = login(platformToken)
	const result = sibilla(['whoami', '--json'], { signedIn })
	assert.equal(result.status, 0, `whoami exited ${result.status}:\n${result.output}`)
	const answer = JSON.parse(result.stdout) as { address: string; email: string }
	assert.equal(answer.email, target().suiteEmail, `whoami answers ${answer.email}`)
	assert.equal(answer.address, target().platformAddress, `whoami answers the address ${answer.address}`)

	// The directory and every file in it are private.
	const files = readdirSync(signedIn.dir)
	assert.ok(files.length > 0, 'the configuration directory is empty')
	assert.equal(statSync(signedIn.dir).mode & 0o777, 0o700, `the directory is ${(statSync(signedIn.dir).mode & 0o777).toString(8)}`)
	for (const name of files) {
		const mode = statSync(join(signedIn.dir, name)).mode & 0o777
		assert.equal(mode, 0o600, `${name} is ${mode.toString(8)}`)
	}
	for (const name of ['platform.json', 'profile.yaml', 'token', 'ca.crt']) {
		assert.ok(files.includes(name), `the configuration holds no ${name}: ${files.join(', ')}`)
	}
})

test('projects --json lists the suite\'s project with its ref, its status and a URL that answers', async () => {
	const signedIn = signedInFor(platformToken)
	const result = sibilla(['projects', '--json'], { signedIn })
	assert.equal(result.status, 0, `projects --json exited ${result.status}:\n${result.output}`)
	const rows = JSON.parse(result.stdout) as ProjectsJson
	const row = rows.find((entry) => entry.ref === projectRef)
	assert.ok(row !== undefined, `the table has no project with ref ${projectRef}:\n${result.stdout}`)
	assert.equal(row.name, projectName, `the row names ${row.name}`)
	assert.equal(row.status, 'healthy', `the row says ${row.status}`)
	assert.equal(row.url, target().projectUrl(projectRef), `the row has the URL ${row.url}`)

	const answer = await fetch(row.url, { signal: AbortSignal.timeout(30000) })
	assert.ok(answer.status < 500, `GET ${row.url} answered ${answer.status}`)
})

test('projects piped has no escape sequence', () => {
	const signedIn = signedInFor(platformToken)
	const result = sibilla(['projects'], { signedIn })
	assert.equal(result.status, 0, `projects exited ${result.status}:\n${result.output}`)
	assert.ok(!result.stdout.includes('\u001b['), `the piped table has color:\n${JSON.stringify(result.stdout)}`)
	assert.match(result.stdout, /^NAME {2,}REF {2,}STATUS {2,}URL\n/, `the table's header is not the design system's:\n${result.stdout}`)
	assert.ok(result.stdout.includes(projectRef), `the table has no row for ${projectRef}:\n${result.stdout}`)
	assert.ok(result.stdout.includes('healthy'), `the table has no status word:\n${result.stdout}`)
})

test('link by project name links it, and an unknown name exits 1', () => {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-link-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	const signedIn = signedInFor(platformToken)

	const linked = sibilla(['link', projectName, '--workdir', workdir], { signedIn })
	assert.equal(linked.status, 0, `link ${projectName} exited ${linked.status}:\n${linked.output}`)
	assert.ok(
		readdirSync(join(workdir, 'supabase')).includes('.temp'),
		`link wrote no supabase/.temp:\n${linked.output}`,
	)

	const unknown = sibilla(['link', 'no-such-project-of-this-suite'], { signedIn })
	assert.equal(unknown.status, 1, `link with an unknown name exited ${unknown.status}:\n${unknown.output}`)
	assert.match(unknown.stderr, /sibilla projects/, `the error does not point at the list:\n${unknown.stderr}`)
})

test('a passed-through command exits and prints what the official CLI does', () => {
	const signedIn = signedInFor(platformToken)
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-passthrough-'))

	const good = cli(['projects', 'list', '--output-format', 'json'], { signedIn, workdir })
	assert.equal(good.status, 0, `projects list exited ${good.status}:\n${good.output}`)
	assert.ok(good.stdout.includes(projectRef), `the official CLI's own output is not on stdout:\n${good.stdout}`)

	const bad = sibilla(['link', '--project-ref', 'notarefnotarefnotaref'], { signedIn, workdir })
	assert.equal(bad.status, 1, `link with a bad ref exited ${bad.status}, not the official CLI's own code:\n${bad.output}`)
	assert.match(bad.output, /notarefnotarefnotaref/, `the official CLI's own error is not there:\n${bad.output}`)
})

test('--profile is refused with 2', () => {
	const signedIn = signedInFor(platformToken)
	for (const args of [
		['projects', 'list', '--profile', '/tmp/other.yaml'],
		['db', 'push', '--profile=/tmp/other.yaml'],
	]) {
		const result = sibilla(args, { signedIn })
		assert.equal(result.status, 2, `${args.join(' ')} exited ${result.status}:\n${result.output}`)
		assert.match(result.stderr, /supabase/, `the hint does not name supabase itself:\n${result.stderr}`)
	}
})

test('signed out, db push exits 1 and runs nothing', () => {
	const dir = aConfiguration()
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-signedout-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })

	const result = sibilla(['db', 'push', '--remote', '--yes', '--workdir', workdir], {
		signedIn: { dir, token: '' },
	})
	assert.equal(result.status, 1, `db push signed out exited ${result.status}:\n${result.output}`)
	assert.match(result.stderr, /sibilla login/, `the error does not point at login:\n${result.stderr}`)
	assert.ok(
		!readdirSync(join(workdir, 'supabase')).includes('.temp'),
		'something ran and wrote supabase/.temp signed out',
	)
})

test('the caller\'s token and profile pointing elsewhere change nothing', () => {
	const signedIn = signedInFor(platformToken)
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-e2e-callerenv-'))
	const otherProfile = join(workdir, 'other.yaml')
	// A profile of another platform: if it reached the official CLI, the
	// projects would come from there and not from ours.
	const env = {
		...process.env,
		SUPABASE_ACCESS_TOKEN: `sbp_${'d'.repeat(40)}`,
		SUPABASE_PROFILE: otherProfile,
	}
	const result = cli(['projects', 'list', '--output-format', 'json'], { signedIn, workdir, env })
	assert.equal(result.status, 0, `projects list exited ${result.status}:\n${result.output}`)
	assert.ok(result.stdout.includes(projectRef), `the caller's token reached the official CLI:\n${result.stdout}`)
})

test('sibilla whoami and the official whoami both succeed', () => {
	const signedIn = signedInFor(platformToken)
	const ours = sibilla(['whoami'], { signedIn })
	assert.equal(ours.status, 0, `sibilla whoami exited ${ours.status}:\n${ours.output}`)
	assert.ok(ours.stdout.includes(target().suiteEmail), `sibilla whoami answers:\n${ours.stdout}`)

	// The official whoami decodes V1ProfileResponse_Output, so this proves the
	// shape of GET /v1/profile. It runs on its own: `whoami` is a command of
	// ours, so sibilla never passes it through.
	const official = officialCli(['whoami'], { token: platformToken })
	assert.equal(official.status, 0, `the official whoami exited ${official.status}:\n${official.output}`)
})
