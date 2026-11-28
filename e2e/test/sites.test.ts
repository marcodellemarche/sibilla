// A project's static site (decision 0020): the upload, the lookup, the headers,
// a second deploy, a rollback, the refusals, another organization, a magic link
// from the site with nothing set, and the site's own Ingress and certificate
// (decision 0026).

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { X509Certificate } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { connect, type DetailedPeerCertificate } from 'node:tls'
import test from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { sleep, waitForMagicLink } from '../src/clients.ts'
import { suiteContext } from '../src/env.ts'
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

const { projectRef, projectUrl, publishableKey } = suiteContext()
const sitePath = `/platform/projects/${projectRef}/site`
const siteOrigin = target().siteOrigin(projectRef)

// siteFile is one file of a deploy the test builds.
type siteFile = { path: string; body: string }

// tarGz packs files into a gzipped tar in a temporary directory, with the system
// tar, the way a person would build the folder they deploy.
function tarGz(files: siteFile[]): Buffer {
	const directory = mkdtempSync(join(tmpdir(), 'sibilla-site-'))
	try {
		for (const file of files) {
			const full = join(directory, file.path)
			mkdirSync(join(full, '..'), { recursive: true })
			writeFileSync(full, file.body)
		}
		const archive = join(directory, '..', `sibilla-site-${Date.now()}-${Math.random()}.tar.gz`)
		const packed = spawnSync('tar', ['-czf', archive, '-C', directory, '.'], { encoding: 'utf8' })
		assert.equal(packed.status, 0, `tar exited ${packed.status}: ${packed.stderr ?? ''}`)
		const body = readFileSync(archive)
		rmSync(archive, { force: true })
		return body
	} finally {
		rmSync(directory, { recursive: true, force: true })
	}
}

// deploySite uploads an archive and answers the parsed response.
async function deploySite(body: Buffer, token = target().platformToken()): Promise<{ status: number; body: unknown }> {
	const response = await fetch(`${target().apiUrl}${sitePath}/deploys`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/gzip' },
		body,
		signal: AbortSignal.timeout(120000),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

async function readSite(token = target().platformToken()): Promise<Site> {
	const response = await apiRequest(sitePath, token)
	assert.equal(response.status, 200, `GET ${sitePath} answered ${response.status}`)
	return (await response.json()) as Site
}

async function rollback(body = '', token = target().platformToken()): Promise<{ status: number; body: unknown }> {
	const response = await fetch(`${target().apiUrl}${sitePath}/rollback`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
		body,
		signal: AbortSignal.timeout(30000),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

// fetchSite asks the site for a path, with the headers a browser or a script
// sends, and answers the response without following a redirect.
async function fetchSite(path: string, init: RequestInit = {}): Promise<Response> {
	return await fetch(`${siteOrigin}${path}`, { redirect: 'manual', signal: AbortSignal.timeout(30000), ...init })
}

// siteBody asks the site for a path and answers its status and its text.
async function siteBody(path: string, init: RequestInit = {}): Promise<{ status: number; body: string }> {
	const response = await fetchSite(path, init)
	return { status: response.status, body: await response.text() }
}

const home = '<!doctype html><html><body><h1>home v1</h1><script src="/assets/app.js"></script></body></html>'
const script = 'console.log("v1")'

// appDeploy is the number of the deploy that ships home and its script: the
// tests after it deploy other things and go back to it.
let appDeploy = 0

test('before any deploy the site answers 404 and GET says live: null', async () => {
	const site = await readSite()
	assert.equal(site.live, null, `live is ${site.live}, want null`)
	assert.equal(site.deploys.length, 0, `deploys is ${JSON.stringify(site.deploys)}, want none`)
	assert.equal(site.url, target().sitePublicOrigin(projectRef), `url is ${site.url}`)

	const answer = await siteBody('/')
	assert.equal(answer.status, 404, `the site answered ${answer.status} before any deploy`)
})

test('a deploy of a small single-page app answers 201 and the site serves it', async () => {
	const deployed = await deploySite(tarGz([{ path: 'index.html', body: home }, { path: 'assets/app.js', body: script }]))
	assert.equal(deployed.status, 201, `the deploy answered ${deployed.status}: ${JSON.stringify(deployed.body)}`)
	const answer = deployed.body as { number: number; url: string }
	assert.equal(answer.number, 1, `the first deploy is number ${answer.number}`)
	appDeploy = answer.number
	assert.equal(answer.url, target().sitePublicOrigin(projectRef), `the deploy answered url ${answer.url}`)

	const root = await fetchSite('/')
	assert.equal(root.status, 200, `the root answered ${root.status}`)
	assert.equal(await root.text(), home, 'the root is not index.html')
	assert.equal(root.headers.get('content-type'), 'text/html; charset=utf-8', `Content-Type is ${root.headers.get('content-type')}`)

	const js = await fetchSite('/assets/app.js')
	assert.equal(js.status, 200, `the script answered ${js.status}`)
	assert.equal(js.headers.get('content-type'), 'text/javascript; charset=utf-8', `the script is ${js.headers.get('content-type')}`)
	assert.equal(await js.text(), script, 'the script body differs')

	// A deep link with Accept: text/html is the app's shell; a missing script is
	// a 404, because only a navigation falls back.
	const deep = await siteBody('/app/settings', { headers: { Accept: 'text/html' } })
	assert.equal(deep.status, 200, `a deep link answered ${deep.status}`)
	assert.equal(deep.body, home, 'a deep link did not answer the shell')

	const missing = await siteBody('/assets/missing.js')
	assert.equal(missing.status, 404, `a missing script answered ${missing.status}`)
})

test('a text file comes back compressed when asked', async () => {
	// Traefik compresses what the site sends when the client says it accepts it.
	const big = 'the same line, over and over, so it compresses well\n'.repeat(4000)
	const deployed = await deploySite(tarGz([{ path: 'index.html', body: home }, { path: 'notes.txt', body: big }]))
	assert.equal(deployed.status, 201, `the deploy answered ${deployed.status}`)

	const response = await fetchSite('/notes.txt', { headers: { 'Accept-Encoding': 'gzip' } })
	assert.equal(response.status, 200, `notes.txt answered ${response.status}`)
	assert.equal(response.headers.get('content-encoding'), 'gzip', `Content-Encoding is ${response.headers.get('content-encoding')}`)
	// fetch decodes the body itself, so the bytes compare with what was uploaded.
	assert.equal(await response.text(), big, 'the decompressed bytes differ from what was uploaded')
})

test('a second deploy is visible on the next request and a rollback brings the first back', async () => {
	const second = '<!doctype html><html><body><h1>home v2</h1></body></html>'
	assert.notEqual(appDeploy, 0, 'the deploy of the app did not run')

	const deployed = await deploySite(tarGz([{ path: 'index.html', body: second }]))
	assert.equal(deployed.status, 201, `the second deploy answered ${deployed.status}`)
	const number = (deployed.body as { number: number }).number

	const next = await siteBody('/')
	assert.equal(next.body, second, 'the second deploy is not live on the next request')

	// The app deploy's own file is gone: the live pointer names one deploy.
	assert.equal((await siteBody('/assets/app.js')).status, 404, "the app deploy's script is still served")

	// A number goes straight to the deploy that shipped the app, which is a
	// rollback of more than one step and still one row.
	const back = await rollback(JSON.stringify({ number: appDeploy }))
	assert.equal(back.status, 200, `rollback answered ${back.status}: ${JSON.stringify(back.body)}`)
	assert.equal((back.body as { number: number }).number, appDeploy, 'rollback did not move to the app deploy')
	assert.equal((await siteBody('/')).body, home, 'the app deploy is not live after the rollback')
	assert.equal((await siteBody('/assets/app.js')).status, 200, "the app deploy's script did not come back")

	// A number goes forward again, to the deploy just made.
	const forward = await rollback(JSON.stringify({ number }))
	assert.equal(forward.status, 200, `rolling forward answered ${forward.status}: ${JSON.stringify(forward.body)}`)
	assert.equal((await siteBody('/')).body, second, 'rolling forward did not serve the second deploy')

	// Without a number it is the highest deploy below the live one.
	const before = await rollback()
	assert.equal(before.status, 200, `a rollback to the previous deploy answered ${before.status}: ${JSON.stringify(before.body)}`)
	const moved = (before.body as { number: number }).number
	assert.ok(moved < number, `a rollback without a number moved to ${moved}, which is not below ${number}`)

	// The deploy that is live already, and one that does not exist.
	const live = await rollback(JSON.stringify({ number: moved }))
	assert.equal(live.status, 409, `rolling to the live deploy answered ${live.status}, want 409`)
	const missing = await rollback(JSON.stringify({ number: number + 99 }))
	assert.equal(missing.status, 404, `rolling to a deploy that does not exist answered ${missing.status}, want 404`)

	// Back to the second deploy, so the files after this one see a known site.
	const again = await rollback(JSON.stringify({ number }))
	assert.equal(again.status, 200, `rolling back to the second deploy answered ${again.status}`)
})

test('a reader never sees a version that is neither of the two', async () => {
	// Two deploys that differ in every byte, alternated while a reader polls two
	// files that carry the same marker: an answer that is neither version, or an
	// error, means the switch was not atomic.
	const one = 'A'.repeat(20000)
	const two = 'B'.repeat(20000)
	const files = (marker: string): siteFile[] => [
		{ path: 'index.html', body: marker },
		{ path: 'marker.txt', body: marker },
	]

	const first = await deploySite(tarGz(files(one)))
	assert.equal(first.status, 201)
	const firstNumber = (first.body as { number: number }).number
	const second = await deploySite(tarGz(files(two)))
	assert.equal(second.status, 201)
	const secondNumber = (second.body as { number: number }).number

	// Each request reads one deploy, so two requests may answer two versions;
	// what may never happen is a body that is neither, or an error.
	let stop = false
	const failures: string[] = []
	const seen = new Set<string>()
	const reader = (async () => {
		while (!stop) {
			for (const path of ['/index.html', '/marker.txt']) {
				const answer = await siteBody(path)
				if (answer.status !== 200) failures.push(`${path} answered ${answer.status}`)
				else if (answer.body !== one && answer.body !== two) {
					failures.push(`${path} answered ${answer.body.length} bytes that are neither version`)
				} else seen.add(answer.body)
			}
		}
	})()

	for (let i = 0; i < 40; i++) {
		const moved = await rollback(JSON.stringify({ number: i % 2 === 0 ? firstNumber : secondNumber }))
		assert.equal(moved.status, 200, `a rollback during the reads answered ${moved.status}`)
	}
	stop = true
	await reader
	assert.deepEqual(failures, [], `the reader saw: ${failures.slice(0, 5).join(', ')}`)
	assert.equal(seen.size, 2, 'the reader never saw one of the two versions, so it proves nothing')
})

test('an archive with ../x, one with a symlink and one without index.html are each 400 and change nothing', async () => {
	const before = await readSite()

	const directory = mkdtempSync(join(tmpdir(), 'sibilla-site-'))
	try {
		writeFileSync(join(directory, 'index.html'), home)
		writeFileSync(join(directory, 'evil'), 'x')
		spawnSync('ln', ['-s', '/etc/passwd', join(directory, 'link')])
		// -P keeps the ../ that the rename puts in the archive. Each archive has
		// an index.html of its own, so nothing but its one fault can refuse it.
		const pack = (...args: string[]): Buffer => {
			const packed = spawnSync('tar', ['-czPf', '-', '-C', directory, ...args], { encoding: 'buffer' })
			assert.equal(packed.status, 0, `tar exited ${packed.status}`)
			return packed.stdout
		}
		const refusals: { name: string; body: Buffer; message: RegExp }[] = [
			{ name: 'a path that climbs out', body: pack('--transform', 's|^evil$|../x|', 'index.html', 'evil'), message: /\.\.\/x/ },
			{ name: 'a symlink', body: pack('index.html', 'link'), message: /link: only regular files/ },
			{ name: 'no index.html', body: pack('evil'), message: /index\.html is missing/ },
		]
		for (const refusal of refusals) {
			const answer = await deploySite(refusal.body)
			assert.equal(answer.status, 400, `${refusal.name} answered ${answer.status}: ${JSON.stringify(answer.body)}`)
			assert.match((answer.body as { message: string }).message, refusal.message, `${refusal.name} was refused for another reason`)
		}
	} finally {
		rmSync(directory, { recursive: true, force: true })
	}

	const after = await readSite()
	assert.deepEqual(after, before, 'a refused upload changed the site')
})

test('another organization gets 404 on the three routes', async () => {
	const outsider = target().bootstrapUser({
		email: `sites-outsider-${Date.now()}@${target().domain}`,
		orgSlug: 'sites-outsider',
		orgName: 'Sites Outsider',
	})

	const read = await apiRequest(sitePath, outsider)
	assert.equal(read.status, 404, `an outsider reading the site got ${read.status}`)

	const deploy = await deploySite(tarGz([{ path: 'index.html', body: home }]), outsider)
	assert.equal(deploy.status, 404, `an outsider deploying got ${deploy.status}`)

	const back = await rollback('', outsider)
	assert.equal(back.status, 404, `an outsider rolling back got ${back.status}`)
})

test('a magic link asked for with no emailRedirectTo lands on the site with an access_token', async () => {
	// The project's settings were never set, so the site is the default.
	const config = await apiRequest(`/v1/projects/${projectRef}/config/auth`)
	assert.equal(config.status, 200, `GET config/auth answered ${config.status}`)
	const auth = (await config.json()) as { site_url: string; uri_allow_list: string }
	assert.equal(auth.site_url, target().sitePublicOrigin(projectRef), `site_url is ${auth.site_url}`)
	assert.ok(
		auth.uri_allow_list.split(',').includes(`${target().sitePublicOrigin(projectRef)}/**`),
		`uri_allow_list is ${auth.uri_allow_list}, which does not allow the site`,
	)

	const email = `e2e-sites-${Date.now()}-${Math.random().toString(16).slice(2, 10)}@example.com`
	const client = createClient(projectUrl, publishableKey, { auth: { persistSession: false, autoRefreshToken: false } })
	let requested = false
	for (let attempt = 1; attempt <= 10 && !requested; attempt++) {
		const { error } = await client.auth.signInWithOtp({ email, options: { shouldCreateUser: true } })
		if (error === null) {
			requested = true
			break
		}
		const status = error.status ?? 0
		if (status !== 429 && status !== 503) throw new Error(`magic link for ${email}: ${status} ${error.message}`)
		await sleep(1200)
	}
	assert.ok(requested, `magic link for ${email}: the project kept refusing`)

	const mail = await waitForMagicLink(email)
	const followed = await fetch(target().hostUrl(mail.link), { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	assert.equal(followed.status, 303, `following the link answered ${followed.status}`)
	const location = followed.headers.get('location') ?? ''
	assert.ok(
		location.startsWith(target().sitePublicOrigin(projectRef)),
		`the link landed on ${location}, want the site ${target().sitePublicOrigin(projectRef)}`,
	)
	assert.match(location, /[#&]access_token=/, `the redirect to ${location} carries no access_token`)
})

test('a magic link asked for with emailRedirectTo lands on that page of the site', async () => {
	const email = `e2e-sites-welcome-${Date.now()}-${Math.random().toString(16).slice(2, 10)}@example.com`
	const client = createClient(projectUrl, publishableKey, { auth: { persistSession: false, autoRefreshToken: false } })
	const wanted = `${target().sitePublicOrigin(projectRef)}/welcome`

	let requested = false
	for (let attempt = 1; attempt <= 10 && !requested; attempt++) {
		const { error } = await client.auth.signInWithOtp({
			email,
			options: { shouldCreateUser: true, emailRedirectTo: wanted },
		})
		if (error === null) {
			requested = true
			break
		}
		const status = error.status ?? 0
		if (status !== 429 && status !== 503) throw new Error(`magic link for ${email}: ${status} ${error.message}`)
		await sleep(1200)
	}
	assert.ok(requested, `magic link for ${email}: the project kept refusing`)

	const mail = await waitForMagicLink(email)
	const followed = await fetch(target().hostUrl(mail.link), { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	assert.equal(followed.status, 303, `following the link answered ${followed.status}`)
	const location = followed.headers.get('location') ?? ''
	assert.ok(location.startsWith(wanted), `the link landed on ${location}, want ${wanted}`)
})

const engineAccount = 'system:serviceaccount:sibilla-system:sibilla-api'

function kubectl(args: string[], input?: string): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		input,
		env: { ...process.env, KUBECONFIG: target().kubeconfigPath() },
	})
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

// sitePeerCertificate opens TLS to the site host, trusting only the target's
// CA, and answers whether the name verified and the certificate's fingerprint.
function sitePeerCertificate(host: string): Promise<{ authorized: boolean; error: string; fingerprint: string; names: string }> {
	const platform = target()
	return new Promise((resolve, reject) => {
		const socket = connect({
			host: '127.0.0.1',
			port: platform.httpsPort,
			servername: host,
			ca: readFileSync(platform.caCertPath()),
			rejectUnauthorized: false,
		})
		socket.setTimeout(15000, () => socket.destroy(new Error(`TLS to ${host} timed out`)))
		socket.once('secureConnect', () => {
			const certificate = socket.getPeerCertificate() as DetailedPeerCertificate
			resolve({
				authorized: socket.authorized,
				error: String(socket.authorizationError ?? ''),
				fingerprint: certificate.fingerprint256,
				names: certificate.subjectaltname ?? '',
			})
			socket.end()
		})
		socket.once('error', reject)
	})
}

if (target().name === 'local') {
	const siteName = `sibilla-site-${projectRef}`
	const siteHost = `${projectRef}.site.${target().domain}`

	test('the site answers with a valid certificate from its own Ingress, which the project’s does not share', async () => {
		const routed = kubectl(['get', 'ingress', '-n', 'sibilla-system', siteName, '-o', 'jsonpath={.spec.rules[0].host} {.spec.tls[0].secretName}'])
		assert.equal(routed.status, 0, `no Ingress ${siteName}:\n${routed.output}`)
		assert.equal(routed.output.trim(), `${siteHost} ${siteName}`)

		// The Secret is written a moment after the Ingress, and Traefik loads it a
		// moment after that.
		let served = { authorized: false, error: '', fingerprint: '', names: '' }
		let own = ''
		for (let attempt = 0; attempt < 60; attempt++) {
			const secret = kubectl(['get', 'secret', '-n', 'sibilla-system', siteName, '-o', 'jsonpath={.data.tls\\.crt}'])
			if (secret.status === 0 && secret.output.trim() !== '') {
				own = new X509Certificate(Buffer.from(secret.output.trim(), 'base64')).fingerprint256
				served = await sitePeerCertificate(siteHost)
				if (served.authorized && served.fingerprint === own) break
			}
			await sleep(2000)
		}
		assert.ok(served.authorized, `${siteHost} presented a certificate that does not verify: ${served.error}, names ${served.names}`)
		assert.equal(served.fingerprint, own, `${siteHost} is served with ${served.names}, not the certificate of ${siteName}`)

		const project = kubectl(['get', 'certificate', '-n', projectRef, '-o', 'jsonpath={range .items[*]}{.spec.dnsNames}{"\\n"}{end}'])
		assert.equal(project.status, 0, `cannot read the project's certificates:\n${project.output}`)
		assert.ok(project.output.includes(`${projectRef}.${target().domain}`), `the project's certificates are ${project.output}`)
		assert.ok(!project.output.includes(siteHost), `the project's own certificate still names the site: ${project.output}`)
	})

	test('the engine’s account may write only a site’s own Ingress for its own host', () => {
		const other = 'zzzzzzzzzzzzzzzzzzzz'
		const ingress = (
			name: string,
			host: string,
			options: {
				service?: string
				secret?: string
				labels?: Record<string, string>
				annotations?: Record<string, string>
				tls?: boolean
				// more is the hosts after the first, with tlsHosts what the
				// certificate names when it is not every host.
				more?: string[]
				tlsHosts?: string[]
			} = {},
		) =>
			JSON.stringify({
				apiVersion: 'networking.k8s.io/v1',
				kind: 'Ingress',
				metadata: {
					name,
					namespace: 'sibilla-system',
					labels: options.labels ?? { 'sibilla.dev/project-site': 'true', 'sibilla.dev/site-project': name.replace('sibilla-site-', '') },
					annotations: options.annotations ?? { 'cert-manager.io/cluster-issuer': 'sibilla-local-ca' },
				},
				spec: {
					ingressClassName: 'traefik',
					rules: [host, ...(options.more ?? [])].map((one) => ({
						host: one,
						http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: options.service ?? 'sibilla-sites', port: { number: 80 } } } }] },
					})),
					...(options.tls === false ? {} : { tls: [{ hosts: options.tlsHosts ?? [host, ...(options.more ?? [])], secretName: options.secret ?? name }] }),
				},
			})
		const create = (manifest: string) => kubectl(['create', '--dry-run=server', '--as', engineAccount, '-f', '-'], manifest)
		const otherName = `sibilla-site-${other}`
		const otherHost = `${other}.site.${target().domain}`

		const otherAPIHost = `${other}.${target().domain}`
		const allowed = create(ingress(otherName, otherHost))
		assert.equal(allowed.status, 0, `the policy refused a site's own shape:\n${allowed.output}`)
		// A project with no backend: its API host after its site host.
		const withAPIHost = create(ingress(otherName, otherHost, { more: [otherAPIHost] }))
		assert.equal(withAPIHost.status, 0, `the policy refused the site of a project with no backend:\n${withAPIHost.output}`)

		const refusals: [string, string][] = [
			['another project’s host', ingress(otherName, siteHost)],
			['the project’s API host', ingress(otherName, `${other}.${target().domain}`)],
			['a platform host', ingress(otherName, `console.${target().domain}`)],
			['a host outside the platform', ingress(otherName, 'app.example.com')],
			['a name that is not a ref', ingress('sibilla-site-short', `short.site.${target().domain}`)],
			['another backend', ingress(otherName, otherHost, { service: 'sibilla-api' })],
			['the platform’s certificate', ingress(otherName, otherHost, { secret: 'sibilla-tls' })],
			['no certificate', ingress(otherName, otherHost, { tls: false })],
			['another issuer', ingress(otherName, otherHost, { annotations: { 'cert-manager.io/cluster-issuer': 'letsencrypt' } })],
			['an annotation of its own', ingress(otherName, otherHost, { annotations: { 'cert-manager.io/cluster-issuer': 'sibilla-local-ca', 'traefik.ingress.kubernetes.io/router.entrypoints': 'web' } })],
			['another project’s label', ingress(otherName, otherHost, { labels: { 'sibilla.dev/project-site': 'true', 'sibilla.dev/site-project': projectRef } })],
			['both kinds’ labels', ingress(otherName, otherHost, { labels: { 'sibilla.dev/project-site': 'true', 'sibilla.dev/site-project': other, 'sibilla.dev/custom-domain': 'true' } })],
			['no label', ingress(otherName, otherHost, { labels: { 'sibilla.dev/site-project': other } })],
			['another project’s API host second', ingress(otherName, otherHost, { more: [`${projectRef}.${target().domain}`] })],
			['the console second', ingress(otherName, otherHost, { more: [`console.${target().domain}`] })],
			['the API host first', ingress(otherName, otherAPIHost, { more: [otherHost] })],
			['a third host', ingress(otherName, otherHost, { more: [otherAPIHost, 'app.example.com'] })],
			['the API host twice', ingress(otherName, otherHost, { more: [otherAPIHost, otherAPIHost] })],
			['a certificate without the API host', ingress(otherName, otherHost, { more: [otherAPIHost], tlsHosts: [otherHost] })],
		]
		for (const [what, manifest] of refusals) {
			const refused = create(manifest)
			assert.notEqual(refused.status, 0, `the policy let through ${what}`)
			assert.match(refused.output, /denied|forbidden/i, `${what} was refused for another reason:\n${refused.output}`)
		}

		// The platform's own wildcard for the sites cannot be turned into one.
		const wildcard = kubectl([
			'patch', 'ingress', '-n', 'sibilla-system', 'sibilla-sites', '--dry-run=server', '--as', engineAccount,
			'--type', 'merge', '-p', '{"metadata":{"labels":{"sibilla.dev/project-site":"true"}}}',
		])
		assert.notEqual(wildcard.status, 0, 'the engine account could change the sites’ wildcard Ingress')
	})
}
