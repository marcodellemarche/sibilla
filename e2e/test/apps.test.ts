// An app (decision 0027): an image the suite builds and pushes itself, from its
// deploy on a project with no backend to the project's delete.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test, { after, before } from 'node:test'
import { privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { e2eRoot, repoRoot, suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

type Deploy = { number: number; kind: string; image: string | null; digest: string | null; state: string; reason: string; live: boolean }
type Site = { live: number | null; pending: number | null; deploys: Deploy[] }
type Attempt = { ok: boolean; status: number; error: string }
type Echo = { method: string; host: string; path: string; body: string; headers: Record<string, string>; cookies: Record<string, string> }

const platform = target()
const registry = platform.imageRegistry
const suite = suiteContext()
const run = randomBytes(4).toString('hex')
const domain = `app-${run}.localhost`
const marker = `files-${run}`
const engineAccount = 'system:serviceaccount:sibilla-system:sibilla-api'
let ref = ''
let deleted = false
let appImage = ''
let crashImage = ''

function kubectl(args: string[], input?: string): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		input,
		env: { ...process.env, KUBECONFIG: platform.kubeconfigPath() },
	})
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

function docker(args: string[]): string {
	const result = spawnSync('docker', args, { encoding: 'utf8', cwd: repoRoot })
	if (result.status !== 0) throw new Error(`docker ${args.join(' ')} exited ${result.status}:\n${result.stdout}${result.stderr}`)
	return result.stdout.trim()
}

// buildImage builds the test app, pushes it to the environment's registry and
// answers the reference by digest the cluster pulls.
function buildImage(mode: string): string {
	const versions = spawnSync('bash', ['-c', 'source deploy/versions.env && printf %s "$SIBILLA_API_BUILD_IMAGE"'], { cwd: repoRoot, encoding: 'utf8' })
	assert.equal(versions.status, 0, versions.stderr)
	assert.ok(registry !== null)
	const tag = `${registry.push}/sibilla-e2e-app:${mode}-${run}`
	docker(['build', '-q', '--build-arg', `BUILD_IMAGE=${versions.stdout}`, '--build-arg', `MODE=${mode}`, '-t', tag, join(e2eRoot, 'app-image')])
	docker(['push', '-q', tag])
	const pushed = docker(['inspect', '-f', '{{range .RepoDigests}}{{println .}}{{end}}', tag])
		.split('\n')
		.find((line) => line.startsWith(`${registry.push}/sibilla-e2e-app@`))
	assert.ok(pushed !== undefined, `no digest for ${tag}`)
	return pushed.replace(registry.push, registry.cluster)
}

async function waitFor<T>(what: string, seconds: number, probe: () => Promise<T | null>): Promise<T> {
	const deadline = Date.now() + seconds * 1000
	let last: unknown = null
	while (Date.now() < deadline) {
		try {
			const value = await probe()
			if (value !== null) return value
		} catch (error) {
			last = error
		}
		await new Promise((resolve) => setTimeout(resolve, 2000))
	}
	throw new Error(`${what} after ${seconds} s${last === null ? '' : `: ${String(last)}`}`)
}

async function api(path: string, init: RequestInit = {}): Promise<{ status: number; body: unknown; text: string }> {
	const response = await apiRequest(`/platform/projects/${ref}${path}`, platform.platformToken(), init)
	const text = await response.text()
	let body: unknown = null
	try {
		body = JSON.parse(text)
	} catch {
		body = null
	}
	return { status: response.status, body, text }
}

const json = (method: string, body: unknown): RequestInit => ({
	method,
	headers: { 'Content-Type': 'application/json' },
	body: JSON.stringify(body),
})

async function site(): Promise<Site> {
	const answer = await api('/site')
	assert.equal(answer.status, 200, answer.text)
	return answer.body as Site
}

async function deployImage(image: string): Promise<Deploy> {
	const answer = await api('/site/deploys', json('POST', { image, port: 3000, memory_mib: 128 }))
	assert.equal(answer.status, 202, answer.text)
	const deploy = answer.body as Deploy
	assert.equal(deploy.state, 'pending')
	assert.equal(deploy.live, false)
	return deploy
}

async function waitLive(number: number): Promise<void> {
	await waitFor(`deploy ${number} is not live`, 300, async () => {
		const current = await site()
		const deploy = current.deploys.find((one) => one.number === number)
		assert.notEqual(deploy?.state, 'failed', `deploy ${number} failed: ${deploy?.reason}`)
		return current.live === number ? true : null
	})
}

// fromSite asks the site's host, through Traefik and the sites server.
async function fromSite(path: string, init: RequestInit = {}, origin = platform.siteOrigin(ref)): Promise<Response> {
	return await fetch(`${origin}${path}`, { redirect: 'manual', signal: AbortSignal.timeout(15000), ...init })
}

async function echo(path: string, init: RequestInit = {}, origin?: string): Promise<Echo> {
	const response = await fromSite(path, init, origin)
	assert.equal(response.status, 200, `${path} answered ${response.status}`)
	return (await response.json()) as Echo
}

// fromApp has the app try a connection, and answers what it got.
async function fromApp(path: string): Promise<Attempt> {
	const response = await fromSite(path, {}, undefined)
	assert.equal(response.status, 200, `${path} answered ${response.status}`)
	return (await response.json()) as Attempt
}

if (registry === null) {
	test('apps need a registry the suite can push to, which this target has not', { skip: true }, () => {})
} else {
	before(async () => {
		appImage = buildImage('serve')
		crashImage = buildImage('crash')

		const orgs = await apiRequest('/v1/organizations')
		const org = ((await orgs.json()) as { id: string }[])[0]?.id
		assert.ok(org !== undefined, 'the token has no organization')
		const created = await apiRequest('/v1/projects', platform.platformToken(), json('POST', { name: `app ${run}`, organization_slug: org, backend: false }))
		const body = (await created.json()) as { ref: string }
		assert.equal(created.status, 201, JSON.stringify(body))
		ref = body.ref
		console.log(`   > project for the app, ref ${ref}`)
	})

	after(async () => {
		if (ref !== '' && !deleted) await deleteProject(ref).catch(() => undefined)
		if (ref !== '') await apiRequest(`/platform/projects/${ref}/site/domains/${domain}`, platform.platformToken(), { method: 'DELETE' }).catch(() => undefined)
	})

	test('an image deploy goes live once ready, and the site host reaches the app', async () => {
		const folder = privateDirectory('sibilla-e2e-apps-')
		writeFileSync(join(folder, 'index.html'), `<!doctype html><h1>${marker}</h1>`)
		const deployed = sibilla(['deploy', folder, '--project', ref], { signedIn: signedInFor(platform.platformToken()) })
		assert.equal(deployed.status, 0, deployed.output)

		const env = await api('/app/env', json('PUT', { set: { GREETING: 'hello' } }))
		assert.equal(env.status, 200, env.text)
		assert.ok(!env.text.includes('hello'), 'the variables answer carries a value')

		const deploy = await deployImage(appImage)
		assert.equal(deploy.number, 2)
		assert.equal(deploy.kind, 'image')
		await waitLive(2)

		const namespace = kubectl(['get', 'namespace', `sibilla-app-${ref}`, '-o', 'jsonpath={.metadata.labels}'])
		assert.equal(namespace.status, 0, namespace.output)
		assert.match(namespace.output, /"pod-security.kubernetes.io\/enforce":"restricted"/)
		assert.match(namespace.output, /"sibilla.dev\/app":"true"/)

		const got = await echo('/echo?x=1')
		assert.equal(got.method, 'GET')
		assert.equal(got.host, new URL(platform.siteOrigin(ref)).host)
		assert.equal(got.headers['x-forwarded-proto'], 'https')
		assert.equal(got.headers['x-forwarded-host'], new URL(platform.siteOrigin(ref)).host)
		assert.ok((got.headers['x-forwarded-for'] ?? '') !== '', 'no X-Forwarded-For')

		const posted = await echo('/echo', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"tag":"posts"}' })
		assert.equal(posted.method, 'POST')
		assert.equal(posted.body, '{"tag":"posts"}')

		const cookie = await fromSite('/cookie')
		assert.match(cookie.headers.get('set-cookie') ?? '', /__prerender_bypass=e2e/)
		const withCookie = await echo('/echo', { headers: { Cookie: '__prerender_bypass=e2e' } })
		assert.equal(withCookie.cookies.__prerender_bypass, 'e2e')

		const redirected = await fromSite('/by-host')
		assert.equal(redirected.status, 307)
		assert.equal(redirected.headers.get('location'), `/landed-${ref}`)

		const greeting = (await (await fromSite('/env?name=GREETING')).json()) as { value: string }
		assert.equal(greeting.value, 'hello')
		const port = (await (await fromSite('/env?name=PORT')).json()) as { value: string }
		assert.equal(port.value, '3000')

		const streamed = await (await fromSite('/stream')).text()
		assert.equal(streamed, 'part 0\npart 1\npart 2\n')

		const logs = await api('/app/logs?tail=20')
		assert.equal(logs.status, 200, logs.text)
		assert.match(logs.text, /listening on 0\.0\.0\.0:3000/)
	})

	test('a custom domain reaches the app with its own host', async () => {
		const added = await apiRequest(`/platform/projects/${ref}/site/domains`, platform.platformToken(), json('POST', { host: domain }))
		assert.equal(added.status, 201, await added.text())
		const origin = `https://${domain}:${platform.httpsPort}`
		const redirected = await waitFor(`${domain} does not reach the app`, 180, async () => {
			const response = await fromSite('/by-host', {}, origin)
			return response.status === 307 ? response : null
		})
		assert.equal(redirected.headers.get('location'), `/landed-app-${run}`)
		const got = await echo('/echo', {}, origin)
		assert.equal(got.host, `${domain}:${platform.httpsPort}`)
	})

	test('the app reaches the internet and its project’s public address, and nothing inside the cluster', async () => {
		const traefik = kubectl(['get', 'service', '-n', 'kube-system', 'traefik', '-o', 'jsonpath={.status.loadBalancer.ingress[0].ip}'])
		assert.equal(traefik.status, 0, traefik.output)
		const publicAddress = traefik.output.trim()
		assert.notEqual(publicAddress, '', 'Traefik has no load balancer address')

		// The address a project's host resolves to on a server is the node's,
		// which is what ServiceLB gives Traefik: the same path a client takes.
		for (const host of [`${ref}.${platform.domain}`, `${suite.projectRef}.${platform.domain}`]) {
			const own = await fromApp(`/fetch?url=${encodeURIComponent(`https://${publicAddress}/rest/v1/`)}&host=${encodeURIComponent(host)}`)
			assert.ok(own.ok, `the app cannot reach ${host}: ${own.error}`)
		}

		const internet = await fromApp(`/fetch?url=${encodeURIComponent('https://example.com/')}`)
		assert.ok(internet.ok, `the app cannot reach the internet: ${internet.error}`)

		const database = await fromApp(`/dial?address=${encodeURIComponent('sibilla-db.sibilla-system.svc.cluster.local:5432')}`)
		assert.equal(database.ok, false, 'the app reached the platform database')
		assert.doesNotMatch(database.error, /no such host/, 'DNS does not work for the app, so the refusal proves nothing')

		const platformApi = await fromApp(`/fetch?url=${encodeURIComponent('http://sibilla-api.sibilla-system.svc.cluster.local/healthz')}`)
		assert.equal(platformApi.ok, false, 'the app reached the platform API')

		const node = kubectl(['get', 'nodes', '-o', 'jsonpath={.items[0].status.addresses[?(@.type=="InternalIP")].address}'])
		assert.equal(node.status, 0, node.output)
		const kubelet = await fromApp(`/dial?address=${encodeURIComponent(`${node.output.trim()}:10250`)}`)
		assert.equal(kubelet.ok, false, 'the app reached the kubelet')
		const metadata = await fromApp(`/dial?address=${encodeURIComponent('169.254.169.254:80')}`)
		assert.equal(metadata.ok, false, 'the app reached the metadata address')
	})

	test('a changed variable restarts the app with it', async () => {
		const changed = await api('/app/env', json('PUT', { set: { GREETING: 'ciao' } }))
		assert.equal(changed.status, 200, changed.text)
		await waitFor('the app does not see the new value', 180, async () => {
			const response = await fromSite('/env?name=GREETING')
			if (response.status !== 200) return null
			return ((await response.json()) as { value: string }).value === 'ciao' ? true : null
		})
	})

	test('a failing image leaves the previous deploy serving, with the reason', async () => {
		const failing = await deployImage(crashImage)
		const failed = await waitFor('the crashing deploy did not fail', 360, async () => {
			const answer = await api(`/site/deploys/${failing.number}`)
			assert.equal(answer.status, 200, answer.text)
			const deploy = answer.body as Deploy
			return deploy.state === 'failed' ? deploy : null
		})
		assert.match(failed.reason, /crashing on purpose/)
		const current = await site()
		assert.equal(current.live, 2)
		assert.equal(current.pending, null)
		const greeting = (await (await fromSite('/env?name=GREETING')).json()) as { value: string }
		assert.equal(greeting.value, 'ciao')
	})

	test('a tag on a registry inside the network is refused before anything is stored', async () => {
		const answer = await api('/site/deploys', json('POST', { image: '10.43.0.1:5000/sibilla-e2e-app:latest' }))
		assert.equal(answer.status, 400, answer.text)
		assert.match(answer.text, /not public/)
	})

	test('a rollback to files removes the app, and one to the image runs it again', async () => {
		const toFiles = await api('/site/rollback', json('POST', { number: 1 }))
		assert.equal(toFiles.status, 200, toFiles.text)
		const page = await fromSite('/', { headers: { Accept: 'text/html' } })
		assert.match(await page.text(), new RegExp(marker))
		await waitFor('the app namespace is still there', 180, async () =>
			kubectl(['get', 'namespace', `sibilla-app-${ref}`]).status !== 0 ? true : null)

		const toImage = await api('/site/rollback', json('POST', { number: 2 }))
		assert.equal(toImage.status, 202, toImage.text)
		await waitLive(2)
		const greeting = (await (await fromSite('/env?name=GREETING')).json()) as { value: string }
		assert.equal(greeting.value, 'ciao')
	})

	test('the sibilla CLI deploys, configures and reads the same app', () => {
		const signedIn = signedInFor(platform.platformToken())
		const cli = (args: string[], stdin?: string) => sibilla([...args, '--project', ref], stdin === undefined ? { signedIn } : { signedIn, stdin })

		const secret = `secret-${run}`
		const set = cli(['app', 'env', 'set', 'GREETING=salve', 'CLI_SECRET'], `${secret}\n`)
		assert.equal(set.status, 0, set.output)
		assert.ok(!set.output.includes(secret), 'set printed a value')
		const listed = cli(['app', 'env', 'list', '--json'])
		assert.equal(listed.status, 0, listed.output)
		const names = (JSON.parse(listed.stdout) as { variables: { name: string }[] }).variables.map((one) => one.name)
		assert.ok(names.includes('CLI_SECRET') && names.includes('GREETING'), listed.stdout)
		assert.ok(!listed.output.includes(secret), 'the list carries a value')

		const registrySet = cli(['app', 'registry', 'set', 'registry.example.com', 'e2e'], 'not-a-real-token\n')
		assert.equal(registrySet.status, 0, registrySet.output)
		const shown = cli(['app', 'registry', 'show', '--json'])
		assert.equal(shown.status, 0, shown.output)
		assert.equal((JSON.parse(shown.stdout) as { registry: string }).registry, 'registry.example.com')
		assert.ok(!shown.output.includes('not-a-real-token'), 'show printed the token')
		const cleared = cli(['app', 'registry', 'clear'])
		assert.equal(cleared.status, 0, cleared.output)

		const deployed = cli(['deploy', '--image', appImage, '--memory', '128', '--json'])
		assert.equal(deployed.status, 0, deployed.output)
		const deploy = JSON.parse(deployed.stdout) as Deploy
		assert.equal(deploy.kind, 'image')
		assert.equal(deploy.state, 'ready')
		assert.equal(deploy.live, true)

		const logs = cli(['app', 'logs', '--tail', '20'])
		assert.equal(logs.status, 0, logs.output)
		assert.match(logs.stdout, /listening on 0\.0\.0\.0:3000/)

		const failing = cli(['deploy', '--image', crashImage, '--memory', '128'])
		assert.equal(failing.status, 1, failing.output)
		assert.match(failing.stderr, /failed: the app keeps crashing/)
		assert.match(failing.stderr, /crashing on purpose/)

		const history = cli(['deploys'])
		assert.equal(history.status, 0, history.output)
		// The image is named by its digest, so the list shows it whole.
		const named = appImage.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
		assert.match(history.stdout, new RegExp(`${deploy.number}\\s+image\\s+${named}\\s+live`))
		assert.match(history.stdout, /failed/)

		const back = cli(['rollback', '2'])
		assert.equal(back.status, 0, back.output)
		assert.match(back.stderr, /\(deploy 2\) is live at/)

		const unset = cli(['app', 'env', 'unset', 'CLI_SECRET'])
		assert.equal(unset.status, 0, unset.output)
	})

	test('the engine’s account cannot leave the app namespaces nor break their fence', () => {
		const appNamespace = `sibilla-app-${ref}`
		const dryRun = (manifest: object) => kubectl(['create', '--dry-run=server', '--as', engineAccount, '-f', '-'], JSON.stringify(manifest))
		const refused = (what: string, manifest: object) => {
			const answer = dryRun(manifest)
			assert.notEqual(answer.status, 0, `the engine account could create ${what}`)
			assert.match(answer.output, /denied|forbidden/i, `${what} was refused for another reason:\n${answer.output}`)
		}
		const deployment = (namespace: string, pod: Record<string, unknown>) => ({
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'probe', namespace },
			spec: {
				replicas: 1,
				selector: { matchLabels: { app: 'probe' } },
				template: {
					metadata: { labels: { app: 'probe' } },
					spec: {
						automountServiceAccountToken: false,
						containers: [{ name: 'probe', image: appImage, securityContext: { allowPrivilegeEscalation: false } }],
						...pod,
					},
				},
			},
		})

		const allowed = dryRun(deployment(appNamespace, {}))
		assert.equal(allowed.status, 0, `the policy refused the app's own shape:\n${allowed.output}`)

		refused('a Deployment outside the app namespaces', deployment('default', {}))
		refused('a Deployment on the host network', deployment(appNamespace, { hostNetwork: true }))
		refused('a Deployment with a service account token', deployment(appNamespace, { automountServiceAccountToken: true }))
		refused('a Deployment with a volume', deployment(appNamespace, { volumes: [{ name: 'host', hostPath: { path: '/' } }] }))
		refused('a pod made directly', { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'probe', namespace: appNamespace }, spec: { containers: [{ name: 'probe', image: appImage }] } })
		refused('a NodePort Service', {
			apiVersion: 'v1', kind: 'Service', metadata: { name: 'probe', namespace: appNamespace },
			spec: { type: 'NodePort', selector: { app: 'app' }, ports: [{ port: 80 }] },
		})
		refused('a RoleBinding of sibilla-app outside the app namespaces', {
			apiVersion: 'rbac.authorization.k8s.io/v1', kind: 'RoleBinding', metadata: { name: 'probe', namespace: 'default' },
			roleRef: { apiGroup: 'rbac.authorization.k8s.io', kind: 'ClusterRole', name: 'sibilla-app' },
			subjects: [{ kind: 'ServiceAccount', name: 'sibilla-api', namespace: 'sibilla-system' }],
		})
		refused('an app namespace without Pod Security', {
			apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'sibilla-app-zzzzzzzzzzzzzzzzzzzz', labels: { 'sibilla.dev/app': 'true' } },
		})
		const namespaceAllowed = dryRun({
			apiVersion: 'v1', kind: 'Namespace',
			metadata: {
				name: 'sibilla-app-zzzzzzzzzzzzzzzzzzzz',
				labels: { 'sibilla.dev/app': 'true', 'pod-security.kubernetes.io/enforce': 'restricted', 'pod-security.kubernetes.io/enforce-version': 'v1.37' },
			},
		})
		assert.equal(namespaceAllowed.status, 0, `the policy refused an app namespace of the engine's shape:\n${namespaceAllowed.output}`)
		const otherDeletion = kubectl(['delete', 'namespace', 'sibilla-system', '--dry-run=server', '--as', engineAccount])
		assert.notEqual(otherDeletion.status, 0, 'the engine account could delete sibilla-system')
	})

	test('deleting the project removes its app namespace', async () => {
		await deleteProject(ref)
		deleted = true
		await waitFor('the app namespace outlived its project', 180, async () =>
			kubectl(['get', 'namespace', `sibilla-app-${ref}`]).status !== 0 ? true : null)
	})
}
