// The sibilla CLI itself: login, whoami, the project table, link by name, the
// pass-through to the official CLI and the rules around it.

import assert from 'node:assert/strict'
import { randomBytes } from 'node:crypto'
import { chmodSync, cpSync, mkdirSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import test, { after } from 'node:test'
import { cli, dbEnv, login, officialCli, privateDirectory, readLinkFile, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

const { projectName, projectRef, platformToken } = suiteContext()

type ProjectsJson = { name: string; ref: string; status: string; url: string }[]

// aConfiguration is a private configuration directory of the test's own, which
// goes away when this process exits.
function aConfiguration(): string {
	return privateDirectory('sibilla-e2e-own-config-')
}

// signInWith signs in with the right token into a directory the test made.
function signInWith(token: string, dir: string): { dir: string; token: string } {
	const signedIn = { dir, token }
	const result = sibilla(['login', '--address', target().platformAddress, '--token-stdin', '--ca', target().caCertPath()], {
		signedIn,
		stdin: `${token}\n`,
	})
	assert.equal(result.status, 0, `login exited ${result.status}:\n${result.output}`)
	return signedIn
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

test('login with the right token writes a private configuration and whoami reads it back', (t) => {
	// A directory somebody widened and a token file of mode 0644: login puts
	// both right, so the modes are what login makes and not what the test did.
	const dir = aConfiguration()
	chmodSync(dir, 0o755)
	writeFileSync(join(dir, 'token'), 'not a token\n', { mode: 0o644 })
	chmodSync(join(dir, 'token'), 0o644)

	const signedIn = signInWith(platformToken, dir)
	const result = sibilla(['whoami', '--json'], { signedIn })
	assert.equal(result.status, 0, `whoami exited ${result.status}:\n${result.output}`)
	const answer = JSON.parse(result.stdout) as { address: string; email: string }
	assert.equal(answer.email, target().suiteEmail, `whoami answers ${answer.email}`)
	assert.equal(answer.address, target().platformAddress, `whoami answers the address ${answer.address}`)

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

test('a second login without --ca fails on the local authority and leaves the first sign-in working', () => {
	const signedIn = login(platformToken)
	const before = sibilla(['whoami', '--json'], { signedIn })
	assert.equal(before.status, 0, `whoami before the second login exited ${before.status}:\n${before.output}`)

	const second = sibilla(['login', '--address', target().platformAddress, '--token-stdin'], {
		signedIn,
		stdin: `${platformToken}\n`,
	})
	assert.equal(second.status, 1, `a login without --ca exited ${second.status}:\n${second.output}`)
	assert.match(second.stderr, /--ca/, `the failure does not point at --ca:\n${second.stderr}`)

	const after = sibilla(['whoami', '--json'], { signedIn })
	assert.equal(after.status, 0, `the earlier sign-in stopped working: ${after.status}\n${after.output}`)
	assert.equal(after.stdout, before.stdout, 'the earlier sign-in answers something else now')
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

	// A 404 of the ingress is not "the project answers": the JWKS of the
	// project's own auth is what a working stack serves.
	const answer = await fetch(`${row.url}/auth/v1/.well-known/jwks.json`, { signal: AbortSignal.timeout(30000) })
	assert.equal(answer.status, 200, `GET ${row.url}/auth/v1/.well-known/jwks.json answered ${answer.status}`)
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
	const workdir = privateDirectory('sibilla-e2e-link-')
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
	const workdir = privateDirectory('sibilla-e2e-passthrough-')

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
	const workdir = privateDirectory('sibilla-e2e-signedout-')
	// A run of the official CLI in the suite's own folder leaves a .temp there.
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), {
		recursive: true,
		filter: (source) => basename(source) !== '.temp',
	})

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
	const workdir = privateDirectory('sibilla-e2e-callerenv-')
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

// siteOnlyRef is the project the whole-life test makes, deleted at the end
// whatever happens.
let siteOnlyRef = ''
let siteOnlyDeleted = false

after(async () => {
	if (siteOnlyRef !== '' && !siteOnlyDeleted) await deleteProject(siteOnlyRef).catch(() => undefined)
})

type BackendJson = { project: { name: string; ref: string }; backend: boolean; status: string }

// backendOf is what sibilla backend --json says of the project.
function backendOf(ref: string, signedIn: { dir: string; token: string }): BackendJson {
	const shown = sibilla(['backend', '--project', ref, '--json'], { signedIn })
	assert.equal(shown.status, 0, `backend --json exited ${shown.status}:\n${shown.output}`)
	return JSON.parse(shown.stdout) as BackendJson
}

async function waitForStatus(ref: string, signedIn: { dir: string; token: string }, wanted: string, minutes: number): Promise<void> {
	const deadline = Date.now() + minutes * 60 * 1000
	while (true) {
		const { status } = backendOf(ref, signedIn)
		if (status === wanted) return
		assert.notEqual(status, 'failed', `the project failed on its way to ${wanted}`)
		assert.ok(Date.now() < deadline, `the project is ${status}, not ${wanted}, after ${minutes} minutes`)
		await new Promise((resolve) => setTimeout(resolve, 3000))
	}
}

// siteServes fetches the site until it answers the marker, so a miss is a
// failure only once the time is up.
async function siteServes(ref: string, marker: string, seconds: number): Promise<void> {
	const deadline = Date.now() + seconds * 1000
	let last = ''
	while (Date.now() < deadline) {
		try {
			const response = await fetch(`${target().siteOrigin(ref)}/`, { headers: { Accept: 'text/html' }, signal: AbortSignal.timeout(15000) })
			const body = await response.text()
			if (response.status === 200 && body.includes(marker)) return
			last = `answered ${response.status}`
		} catch (error) {
			last = String(error)
		}
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	assert.fail(`the site of ${ref} does not serve the deploy after ${seconds} s: ${last}`)
}

test('a project that is only a site gets a backend and loses it through sibilla alone', async () => {
	const signedIn = signedInFor(platformToken)
	const organizations = (await (await apiRequest('/v1/organizations')).json()) as { id: string }[]
	const org = organizations[0]?.id
	assert.ok(org !== undefined, 'the token has no organization')
	const name = `cli site only ${randomBytes(3).toString('hex')}`
	const marker = `cli-site-only-${randomBytes(4).toString('hex')}`

	const created = sibilla(['create', name, '--no-backend', '--org', org, '--json'], { signedIn })
	assert.equal(created.status, 0, `create exited ${created.status}:\n${created.output}`)
	const project = JSON.parse(created.stdout) as { name: string; ref: string; status: string; site: string }
	siteOnlyRef = project.ref
	assert.equal(project.name, name)
	assert.equal(project.status, 'site only')
	assert.equal(project.site, target().siteOrigin(project.ref))
	console.log(`   > site-only project of the CLI, ref ${project.ref}`)

	const workdir = privateDirectory('sibilla-e2e-site-only-')
	const linked = sibilla(['link', name], { signedIn, workdir })
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	assert.match(linked.stdout, /is linked; it has no backend, so only sibilla deploy, rollback and domains work here/)
	assert.equal(readLinkFile(workdir, 'project-ref'), project.ref)

	mkdirSync(join(workdir, 'dist'))
	writeFileSync(join(workdir, 'dist', 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	const deployed = sibilla(['deploy', 'dist'], { signedIn, workdir })
	assert.equal(deployed.status, 0, `deploy exited ${deployed.status}:\n${deployed.output}`)
	await siteServes(project.ref, marker, 120)

	const listed = sibilla(['projects', '--json'], { signedIn })
	assert.equal(listed.status, 0, `projects exited ${listed.status}:\n${listed.output}`)
	assert.equal((JSON.parse(listed.stdout) as ProjectsJson).find((row) => row.ref === project.ref)?.status, 'site only')
	assert.equal(backendOf(project.ref, signedIn).backend, false)

	const added = sibilla(['backend', 'add', '--json'], { signedIn, workdir })
	assert.equal(added.status, 0, `backend add exited ${added.status}:\n${added.output}`)
	assert.equal((JSON.parse(added.stdout) as BackendJson).status, 'coming up')
	await waitForStatus(project.ref, signedIn, 'healthy', 20)
	await siteServes(project.ref, marker, 30)

	// With a backend, link is the official CLI's again.
	const backendWorkdir = privateDirectory('sibilla-e2e-site-only-backend-')
	cpSync(join(e2eRoot, 'supabase'), join(backendWorkdir, 'supabase'), { recursive: true, filter: (source) => basename(source) !== '.temp' })
	const relinked = sibilla(['link', name, '--workdir', backendWorkdir], { signedIn, workdir: backendWorkdir, env: dbEnv() })
	assert.equal(relinked.status, 0, `link with a backend exited ${relinked.status}:\n${relinked.output}`)
	assert.doesNotMatch(relinked.output, /it has no backend/)

	const backups = await apiRequest(`/platform/projects/${project.ref}/backups`)
	assert.equal(backups.status, 200, `GET backups answered ${backups.status}`)
	const { enabled } = (await backups.json()) as { enabled: boolean }
	const remove = ['backend', 'remove', '--confirm', name, '--json', ...(enabled ? [] : ['--without-copy'])]
	const removed = sibilla(remove, { signedIn, workdir })
	assert.equal(removed.status, 0, `backend remove exited ${removed.status}:\n${removed.output}`)
	const removal = JSON.parse(removed.stdout) as BackendJson & { final_copy: boolean }
	assert.equal(removal.status, 'removing backend')
	assert.equal(removal.final_copy, enabled)
	await waitForStatus(project.ref, signedIn, 'site only', 15)
	await siteServes(project.ref, marker, 30)

	await deleteProject(project.ref)
	siteOnlyDeleted = true
})
