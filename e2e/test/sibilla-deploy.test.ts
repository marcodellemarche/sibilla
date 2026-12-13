// The site of a real app, all the way through the sibilla binary: link, deploy,
// a magic link sign-in from the app itself, a rollback, and the refusals.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, mkdirSync, readFileSync, readdirSync, symlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test from 'node:test'
import { runInNewContext } from 'node:vm'
import { sleep, waitForMagicLink } from '../src/clients.ts'
import { officialCLIPath, privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot, suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { target } from '../src/target.ts'

type SiteDeploy = {
	number: number
	created_at: string
	created_by: string | null
	files: number
	bytes: number
	live: boolean
}

type Site = { url: string; live: number | null; deploys: SiteDeploy[] }

const { projectName, projectRef, projectUrl, publishableKey } = suiteContext()
const sitePath = `/platform/projects/${projectRef}/site`
const siteOrigin = target().siteOrigin(projectRef)
const sitePublicOrigin = target().sitePublicOrigin(projectRef)
const token = () => signedInFor(target().platformToken())

// siteOf reads the site the way the platform reports it, which is what every
// refusal below is checked against.
async function siteOf(): Promise<Site> {
	const response = await apiRequest(sitePath)
	assert.equal(response.status, 200, `GET ${sitePath} answered ${response.status}`)
	return (await response.json()) as Site
}

// siteBody asks the site for a path and answers its status and its text.
async function siteBody(path: string, init: RequestInit = {}): Promise<{ status: number; body: string }> {
	const response = await fetch(`${siteOrigin}${path}`, { redirect: 'manual', signal: AbortSignal.timeout(30000), ...init })
	return { status: response.status, body: await response.text() }
}

// builtFolder builds the app fixture into a folder of its own with the project's
// address and key written in, next to the supabase-js bundle. marker is what the
// site says about which deploy is live.
function builtFolder(marker: string): string {
	const dist = privateDirectory('sibilla-e2e-site-')
	cpSync(join(e2eRoot, 'site-app'), dist, { recursive: true })
	writeFileSync(
		join(dist, 'assets', 'config.js'),
		`window.SIBILLA_SITE = ${JSON.stringify({ url: projectUrl, key: publishableKey })}\n`,
	)
	cpSync(
		join(e2eRoot, 'node_modules', '@supabase', 'supabase-js', 'dist', 'umd', 'supabase.js'),
		join(dist, 'assets', 'supabase.js'),
	)
	writeFileSync(join(dist, 'version.txt'), `${marker}\n`)
	return dist
}

// linkedWorkdir is a temporary working directory linked to the suite's project
// through sibilla link, which is what a person does once per checkout.
function linkedWorkdir(): string {
	const workdir = privateDirectory('sibilla-e2e-linked-')
	mkdirSync(join(workdir, 'supabase'), { recursive: true })
	cpSync(join(e2eRoot, 'supabase', 'config.toml'), join(workdir, 'supabase', 'config.toml'))
	const linked = sibilla(['link', projectName], { workdir, signedIn: token() })
	assert.equal(linked.status, 0, `sibilla link exited ${linked.status}:\n${linked.output}`)
	assert.ok(readdirSync(join(workdir, 'supabase')).includes('.temp'), 'sibilla link wrote no supabase/.temp')
	return workdir
}

// The smallest stand-in for a browser the app needs. Its fetch sends the site as
// Origin and refuses an answer CORS does not let the site read, with the preflight
// asked for where a browser would.
type Browser = { location: Record<string, unknown>; history: Record<string, unknown>; localStorage: Record<string, unknown>; fetch: typeof fetch }

function newBrowser(landingUrl: string): Browser {
	const storage = new Map<string, string>()
	const parsed = new URL(landingUrl)

	const location = {
		href: parsed.toString(),
		origin: parsed.origin,
		protocol: parsed.protocol,
		host: parsed.host,
		hostname: parsed.hostname,
		port: parsed.port,
		pathname: parsed.pathname,
		search: parsed.search,
		hash: parsed.hash,
	}
	const goTo = (next: string): void => {
		const moved = new URL(next, location.href)
		location.href = moved.toString()
		location.pathname = moved.pathname
		location.search = moved.search
		location.hash = moved.hash
	}

	const localStorage: Record<string, unknown> = {
		getItem: (key: string) => storage.get(key) ?? null,
		setItem: (key: string, value: string) => void storage.set(key, String(value)),
		removeItem: (key: string) => void storage.delete(key),
		clear: () => storage.clear(),
		key: (index: number) => [...storage.keys()][index] ?? null,
		get length() {
			return storage.size
		},
	}

	const history: Record<string, unknown> = {
		replaceState: (_state: unknown, _title: string, next: string) => goTo(next),
		pushState: (_state: unknown, _title: string, next: string) => goTo(next),
	}

	// A browser's own rules: a cross-origin request that is not simple asks for a
	// preflight first, and an answer the site may not read is a refusal.
	const browserFetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
		const requestUrl = new URL(input instanceof Request ? input.url : String(input), location.href)
		const method = (init.method ?? 'GET').toUpperCase()
		const headers = new Headers(init.headers ?? {})
		headers.set('Origin', location.origin)
		const crossOrigin = requestUrl.origin !== location.origin
		const simple =
			(method === 'GET' || method === 'HEAD' || method === 'POST') &&
			[...headers.keys()].every((name) => ['accept', 'accept-language', 'content-language', 'content-type', 'origin'].includes(name)) &&
			(method !== 'POST' || (headers.get('content-type') ?? '').startsWith('application/x-www-form-urlencoded') ||
				(headers.get('content-type') ?? '').startsWith('multipart/form-data') ||
				(headers.get('content-type') ?? '').startsWith('text/plain'))

		if (crossOrigin && !simple) {
			const preflight = await fetch(requestUrl, {
				method: 'OPTIONS',
				headers: {
					Origin: location.origin,
					'Access-Control-Request-Method': method,
					'Access-Control-Request-Headers': [...headers.keys()].filter((name) => name !== 'origin').join(','),
				},
				signal: AbortSignal.timeout(30000),
			})
			assert.ok(
				preflight.status === 200 || preflight.status === 204,
				`the preflight for ${requestUrl} answered ${preflight.status}`,
			)
			const allowed = preflight.headers.get('access-control-allow-origin')
			assert.ok(
				allowed === location.origin || allowed === '*',
				`the preflight for ${requestUrl} allows ${JSON.stringify(allowed)}, not ${location.origin}`,
			)
			// A browser also checks that the method and every header the request
			// really carries are allowed, and refuses the request if one is not.
			const methods = (preflight.headers.get('access-control-allow-methods') ?? '').split(',').map((one) => one.trim().toUpperCase())
			assert.ok(
				methods.includes(method) || methods.includes('*'),
				`the preflight for ${requestUrl} allows ${JSON.stringify(methods)}, not ${method}`,
			)
			const allowedHeaders = (preflight.headers.get('access-control-allow-headers') ?? '')
				.split(',')
				.map((one) => one.trim().toLowerCase())
			const sent = [...headers.keys()].filter((name) => name !== 'origin')
			if (!allowedHeaders.includes('*')) {
				for (const name of sent) {
					assert.ok(
						allowedHeaders.includes(name),
						`the preflight for ${requestUrl} allows ${JSON.stringify(allowedHeaders)}, not ${name}`,
					)
				}
			}
		}

		const response = await fetch(requestUrl, { ...init, headers, signal: AbortSignal.timeout(30000) })
		if (crossOrigin) {
			const allowed = response.headers.get('access-control-allow-origin')
			assert.ok(
				allowed === location.origin || allowed === '*',
				`${requestUrl} answered Access-Control-Allow-Origin ${JSON.stringify(allowed)}, which the site may not read`,
			)
		}
		return response
	}

	return { location: location as unknown as Record<string, unknown>, history, localStorage, fetch: browserFetch as typeof fetch }
}

// element is one of the app's elements, with what a person can do to it.
class Element {
	tag: string
	textContent = ''
	value = ''
	children: Element[] = []
	private listeners = new Map<string, ((event: unknown) => void)[]>()

	constructor(tag: string) {
		this.tag = tag
	}

	appendChild(child: Element): Element {
		this.children.push(child)
		return child
	}

	replaceChildren(...children: Element[]): void {
		this.children = children
	}

	setAttribute(): void {}

	addEventListener(name: string, handler: (event: unknown) => void): void {
		this.listeners.set(name, [...(this.listeners.get(name) ?? []), handler])
	}

	// submit is what a person pressing the button does.
	submit(): void {
		for (const handler of this.listeners.get('submit') ?? []) handler({ preventDefault: () => {} })
	}
}

// runApp fetches the site's own files and runs them at one address, then answers
// the elements, so a test reads what the app says and submits its forms. The page
// is the one the address serves, which is what a browser does: the landing page of
// a link is not always the root.
async function runApp(landingUrl: string, atPath = '/') {
	const html = await siteBody(atPath)
	assert.equal(html.status, 200, `the site answered ${html.status} at ${atPath}`)

	const scripts: string[] = []
	for (const match of html.body.matchAll(/<script src="([^"]+)"><\/script>/g)) {
		const src = match[1] ?? ''
		const script = await siteBody(src)
		assert.equal(script.status, 200, `${src} answered ${script.status}`)
		scripts.push(script.body)
	}

	const browser = newBrowser(landingUrl)
	const elements = new Map<string, Element>()
	for (const match of html.body.matchAll(/id="([^"]+)"/g)) {
		if (match[1] !== undefined) elements.set(match[1], new Element('div'))
	}

	const document = {
		getElementById: (id: string) => elements.get(id) ?? null,
		createElement: (tag: string) => new Element(tag),
		addEventListener: () => {},
		removeEventListener: () => {},
		// The library starts and stops its refresh timer with the page's
		// visibility, and a page of this stand-in is always visible.
		visibilityState: 'visible',
	}

	// window and the global object are the same thing in a page, which is what
	// makes the bundle's `window.supabase` reachable from the app.
	const page: Record<string, unknown> = {
		// The bundle builds a Realtime client when it loads, and that wants a
		// WebSocket. The app never subscribes, so one that does nothing is enough.
		WebSocket: class {
			readyState = 3
			constructor() {}
			close(): void {}
			send(): void {}
			addEventListener(): void {}
			removeEventListener(): void {}
		},
		location: browser.location,
		history: browser.history,
		localStorage: browser.localStorage,
		fetch: browser.fetch,
		document,
		URL,
		URLSearchParams,
		Headers,
		Request,
		Response,
		AbortSignal,
		TextEncoder,
		TextDecoder,
		console,
		setTimeout,
		clearTimeout,
		// The one interval supabase-js starts is the token refresh, which this
		// test never waits for: a timer that never fires keeps the run honest
		// about what it checks and leaves no handle behind.
		setInterval: () => 0,
		clearInterval: () => {},
	}
	page.window = page
	page.self = page
	page.globalThis = page

	runInNewContext(scripts.join('\n;\n'), page)
	assert.ok(page.supabase !== undefined, 'the supabase-js bundle did not load')

	const ready = page.sibillaAppReady as Promise<boolean> | undefined
	assert.ok(ready !== undefined, 'the app exposes no sibillaAppReady promise')
	await ready

	return { elements }
}

// The deploy this file's first app is, and the one the rollback goes back to.
// The suite's earlier tests deploy to this project too, so the numbers are
// counted from where it stood when this file started. The linked directory is
// the one every command without --project runs from.
let firstApp = 0
let deployCount = 0
let workdir = ''

test('a linked directory deploys the built app with no --project', async () => {
	const before = await siteOf()
	deployCount = before.deploys.length

	workdir = linkedWorkdir()
	const deployed = sibilla(['deploy', builtFolder('v1')], { workdir, signedIn: token() })
	assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)

	const site = await siteOf()
	firstApp = site.live ?? 0
	assert.equal(firstApp, deployCount + 1, `the deploy is ${firstApp}, want ${deployCount + 1}`)
	// Off a terminal a deploy is exactly two plain lines on stderr, the step and
	// its result, and nothing on stdout, which is what a CI log holds.
	assert.deepEqual(
		deployed.stderr.trimEnd().split('\n'),
		[`deploying ${projectName}`, `${projectName} (deploy ${firstApp}) is live at ${sitePublicOrigin}`],
		`stderr is ${JSON.stringify(deployed.stderr)}`,
	)
	assert.equal(deployed.stdout, '', `a deploy wrote on stdout: ${JSON.stringify(deployed.stdout)}`)
	assert.equal(site.deploys.length, deployCount + 1, `the site holds ${site.deploys.length} deploys`)
	assert.ok(
		(site.deploys[0]?.created_by ?? '') !== '',
		`the deploy records no author: ${JSON.stringify(site.deploys[0])}`,
	)

	const version = await siteBody('/version.txt')
	assert.equal(version.status, 200, `/version.txt answered ${version.status}`)
	assert.equal(version.body.trim(), 'v1', 'the deployed app is not the one built')
})

test('an unlinked directory deploys with --project', async () => {
	const workdir = privateDirectory('sibilla-e2e-unlinked-')
	const deployed = sibilla(['deploy', builtFolder('v2'), '--project', projectName], { workdir, signedIn: token() })
	assert.equal(deployed.status, 0, `sibilla deploy --project exited ${deployed.status}:\n${deployed.output}`)
	assert.equal((await siteBody('/version.txt')).body.trim(), 'v2', 'the second deploy is not live')
})

// askedForALink submits the app's sign-in form and waits for the app to say the
// link is on its way.
async function askedForALink(elements: Map<string, Element>, email: string): Promise<void> {
	elements.get('email')!.value = email
	elements.get('sign-in')!.submit()
	for (let attempt = 0; attempt < 40; attempt++) {
		await sleep(250)
		if ((elements.get('status')?.textContent ?? '').includes('on its way')) return
	}
	assert.fail(`the app never said the link was sent: ${elements.get('status')?.textContent}`)
}

// signInFromTheSite runs the whole magic link flow through the app: the app asks
// for the link, the mail's link is followed, and the app is loaded again at the
// address the link lands on.
async function signInFromTheSite(email: string): Promise<Map<string, Element>> {
	await askedForALink((await runApp(`${siteOrigin}/`)).elements, email)

	const mail = await waitForMagicLink(email)
	const followed = await fetch(target().hostUrl(mail.link), { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	assert.equal(followed.status, 303, `following the mail's link answered ${followed.status}`)
	const landing = followed.headers.get('location') ?? ''
	assert.ok(landing.startsWith(sitePublicOrigin), `the link lands on ${landing}, want ${sitePublicOrigin}`)
	assert.match(landing, /[#&]access_token=/, `the redirect to ${landing} carries no access_token`)

	const landed = new URL(landing)
	return (await runApp(target().hostUrl(landing), `${landed.pathname}${landed.search}`)).elements
}

test('the deployed app signs in with a magic link and reads its own row', async () => {
	const email = `e2e-site-app-${Date.now()}-${Math.random().toString(16).slice(2, 10)}@example.com`
	const elements = await signInFromTheSite(email)

	const who = elements.get('who')?.textContent ?? ''
	assert.ok(who.includes(email), `the app says ${JSON.stringify(who)}, want the signed-in address`)

	// A note written through the app comes back through the app, behind the
	// table's row-level security.
	const body = `hello from the site ${Date.now()}`
	elements.get('body')!.value = body
	elements.get('note')!.submit()
	let saved = false
	for (let attempt = 0; attempt < 40 && !saved; attempt++) {
		await sleep(250)
		saved = (elements.get('status')?.textContent ?? '').includes('note saved')
	}
	assert.ok(saved, `the app never saved the note: ${elements.get('status')?.textContent}`)

	// "note saved" is said after the list is read back, so the list is what the
	// app has already shown.
	const shown = elements.get('notes')?.children.map((child) => child.textContent) ?? []
	assert.equal(shown.length, 1, `the app shows ${shown.length} notes, want its own one`)
	assert.match(shown[0] ?? '', /hello from the site/, 'the note the app shows is not the one it saved')

	// Row-level security from the site's own origin: another user signed in
	// through the same app sees its own notes and never this one.
	const other = `e2e-site-other-${Date.now()}-${Math.random().toString(16).slice(2, 10)}@example.com`
	const theirs = await signInFromTheSite(other)
	assert.ok((theirs.get('who')?.textContent ?? '').includes(other), 'the second user does not sign in')
	const theirNotes = theirs.get('notes')?.children.map((child) => child.textContent) ?? []
	assert.deepEqual(theirNotes, [], `the second user sees ${JSON.stringify(theirNotes)}, which are not its notes`)
})

test('a rollback serves the earlier deploy on the next request and its sign-in still works', async () => {
	const before = await siteOf()
	assert.equal(before.live, deployCount + 2, `live is ${before.live}, want the second app at ${deployCount + 2}`)
	const liveNow = before.live ?? 0

	const rolled = sibilla(['rollback'], { workdir, signedIn: token() })
	assert.equal(rolled.status, 0, `sibilla rollback exited ${rolled.status}:\n${rolled.output}`)
	assert.ok(
		rolled.stdout.includes(`${projectName} (deploy ${liveNow - 1}) is live at ${sitePublicOrigin}`),
		`stdout is ${JSON.stringify(rolled.stdout)}`,
	)

	const after = await siteOf()
	assert.equal(after.live, liveNow - 1, `a rollback moved to ${after.live}, want ${liveNow - 1}`)
	assert.equal((await siteBody('/version.txt')).body.trim(), 'v1', 'the earlier deploy is not served')

	// The earlier deploy's app signs in too.
	const email = `e2e-site-rollback-${Date.now()}-${Math.random().toString(16).slice(2, 10)}@example.com`
	const elements = await signInFromTheSite(email)
	assert.ok((elements.get('who')?.textContent ?? '').includes(email), 'the rolled-back app does not sign in')

	// And forward again, by number, which is what a person does after a look.
	const forward = sibilla(['rollback', String(liveNow)], { workdir, signedIn: token() })
	assert.equal(forward.status, 0, `sibilla rollback ${liveNow} exited ${forward.status}:\n${forward.output}`)
	assert.equal((await siteOf()).live, liveNow, `rolling forward did not make ${liveNow} live`)
	assert.equal((await siteBody('/version.txt')).body.trim(), 'v2', 'rolling forward does not serve the later deploy')
})

test('the refusals leave the live site and the deploys as they were', async () => {
	const before = await siteOf()
	const beforeVersion = (await siteBody('/version.txt')).body

	const dotFile = builtFolder('dot')
	writeFileSync(join(dotFile, '.env'), 'SECRET=1\n')

	const withSymlink = builtFolder('symlink')
	symlinkSync('/etc/passwd', join(withSymlink, 'link'))

	const noIndex = privateDirectory('sibilla-e2e-noindex-')
	writeFileSync(join(noIndex, 'home.html'), '<!doctype html>no index\n')

	// Every refusal is given a folder that is fine, so each one fails for its own
	// reason and not for the first thing the CLI looks at.
	const good = builtFolder('good')
	const cases = [
		{
			name: 'a dot file',
			args: ['deploy', dotFile, '--project', projectName],
			says: '.env: a deploy cannot hold a file or a folder whose name starts with a dot',
		},
		{ name: 'a symlink', args: ['deploy', withSymlink, '--project', projectName], says: 'link: only regular files can be deployed' },
		{ name: 'a folder without index.html', args: ['deploy', noIndex, '--project', projectName], says: 'index.html is missing' },
		{ name: 'an unlinked directory', args: ['deploy', good], says: 'this directory is not linked to a project', workdir: privateDirectory('sibilla-e2e-elsewhere-') },
		// The ref of another organization's project is not among this token's,
		// so the platform never hears about it.
		{
			name: 'a project of another organization',
			args: ['deploy', good, '--project', projectRef],
			says: `no project is named or has the ref ${JSON.stringify(projectRef)}`,
			token: 'outsider',
		},
	]
	const outsider = target().bootstrapUser({
		email: `sibilla-site-outsider-${Date.now()}@${target().domain}`,
		orgSlug: 'site-outsider',
		orgName: 'Site Outsider',
	}).token

	for (const refusal of cases) {
		const signedIn = refusal.token === 'outsider' ? signedInFor(outsider) : token()
		const result = sibilla(refusal.args, { workdir: refusal.workdir ?? e2eRoot, signedIn })
		assert.equal(result.status, 1, `${refusal.name} exited ${result.status}:\n${result.output}`)
		assert.equal(result.stdout, '', `${refusal.name} wrote on stdout: ${JSON.stringify(result.stdout)}`)
		assert.ok(result.stderr.includes(refusal.says), `${refusal.name} does not say ${refusal.says}: ${result.stderr}`)
	}

	const after = await siteOf()
	assert.deepEqual(after, before, 'a refusal changed the site')
	assert.equal((await siteBody('/version.txt')).body, beforeVersion, 'a refusal changed what the site serves')
})

test('the deployed app is the same bytes the folder holds', async () => {
	const dist = builtFolder('bytes')
	const deployed = sibilla(['deploy', dist, '--project', projectName, '--json'], { workdir: e2eRoot, signedIn: token() })
	assert.equal(deployed.status, 0, `sibilla deploy --json exited ${deployed.status}:\n${deployed.output}`)
	assert.equal(deployed.stderr.includes('deploying'), false, `--json printed a step line: ${deployed.stderr}`)

	const answer = JSON.parse(deployed.stdout) as {
		project: { name: string; ref: string }
		number: number
		url: string
		files: number
		bytes: number
	}
	assert.ok(answer.number > 0, `the answer names deploy ${answer.number}`)
	assert.ok(answer.files > 0 && answer.bytes > 0, `the answer counts ${answer.files} files, ${answer.bytes} bytes`)
	assert.equal(answer.project.ref, projectRef, `the answer names ${answer.project.ref}`)
	assert.equal(answer.url, sitePublicOrigin, `the answer names ${answer.url}`)

	for (const name of ['index.html', 'assets/app.js', 'assets/config.js', 'version.txt']) {
		const served = await fetch(`${siteOrigin}/${name}`, { signal: AbortSignal.timeout(30000) })
		assert.equal(served.status, 200, `${name} answered ${served.status}`)
		const digest = createHash('sha256').update(Buffer.from(await served.arrayBuffer())).digest('hex')
		const local = createHash('sha256').update(readFileSync(join(dist, name))).digest('hex')
		assert.equal(digest, local, `${name} served is not the file the folder holds`)
	}
})

test('the official CLI has no deploy and no rollback of its own', async () => {
	// These two are ours outright, which is why the routing shadows nothing. The
	// CLI runs in a directory of its own: anywhere under the repository it finds
	// `e2e/supabase` and leaves its update check in `supabase/.temp`.
	const help = spawnSync(officialCLIPath(), ['--help'], {
		cwd: privateDirectory('sibilla-e2e-official-help-'),
		encoding: 'utf8',
		env: {
			...process.env,
			SUPABASE_NO_UPDATE_NOTIFIER: '1',
			SUPABASE_TELEMETRY_DISABLED: '1',
			DO_NOT_TRACK: '1',
		},
	})
	assert.equal(help.status, 0, `the official CLI's help exited ${help.status}`)
	for (const command of ['deploy', 'rollback']) {
		assert.equal(
			new RegExp(`^\\s+${command}\\s`, 'm').test(`${help.stdout ?? ''}${help.stderr ?? ''}`),
			false,
			`the official CLI has a ${command} of its own, so ours shadows it`,
		)
	}
})
