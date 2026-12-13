// A site's custom domain (decision 0023), from its add to its removal, on the
// local environment, whose CA issuer signs any host.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test, { after } from 'node:test'
import { chromium } from 'playwright'
import { ensureChromium, visit } from '../src/browser.ts'
import { privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { consoleCredentials } from '../src/console.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { createProject, deleteProject } from '../src/project.ts'
import { target } from '../src/target.ts'

type Domain = {
	host: string
	url: string
	state: string
	reason: string
	dns: { type: string; name: string; value: string }
}

const { projectRef } = suiteContext()
const platform = target()
const domainsPath = (ref: string): string => `/platform/projects/${ref}/site/domains`
const host = `app-${randomBytes(4).toString('hex')}.localhost`
const engineAccount = 'system:serviceaccount:sibilla-system:sibilla-api'
// The address the suite reaches a custom host on: the platform's own port, since
// the name resolves to this machine.
const customOrigin = (name: string): string => `https://${name}:${platform.httpsPort}`

let second: string | null = null

after(async () => {
	if (second !== null) await deleteProject(second).catch(() => undefined)
	await apiRequest(`${domainsPath(projectRef)}/${host}`, platform.platformToken(), { method: 'DELETE' }).catch(() => undefined)
})

function kubectl(args: string[], input?: string): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		input,
		env: { ...process.env, KUBECONFIG: platform.kubeconfigPath() },
	})
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

async function addDomain(ref: string, name: string): Promise<{ status: number; body: unknown }> {
	const response = await apiRequest(domainsPath(ref), platform.platformToken(), {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ host: name }),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

async function domainsOf(ref: string): Promise<Domain[]> {
	const response = await apiRequest(domainsPath(ref))
	assert.equal(response.status, 200, `GET ${domainsPath(ref)} answered ${response.status}`)
	return ((await response.json()) as { domains: Domain[] }).domains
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

// ingressOf is the name of the Ingress that routes a host, or "" for none.
function ingressOf(name: string): string {
	const listed = kubectl([
		'get', 'ingress', '-n', 'sibilla-system', '-l', 'sibilla.dev/custom-domain=true',
		'-o', `jsonpath={range .items[?(@.spec.rules[0].host=="${name}")]}{.metadata.name}{end}`,
	])
	assert.equal(listed.status, 0, `cannot list the domain Ingresses:\n${listed.output}`)
	return listed.output.trim()
}

// served is what the custom host answers at /, through a TLS check against the
// platform's CA: the certificate has to name the host.
async function served(name: string): Promise<{ status: number; body: string }> {
	const response = await fetch(`${customOrigin(name)}/`, {
		headers: { Accept: 'text/html' },
		redirect: 'manual',
		signal: AbortSignal.timeout(15000),
	})
	return { status: response.status, body: await response.text() }
}

if (platform.name !== 'local') {
	// The VM and a box install with a certificate of their own, and nothing
	// can issue one for a host they do not know: the add says so.
	test('an install with the operator’s own certificate refuses a domain and says why', async () => {
		const added = await addDomain(projectRef, host)
		assert.equal(added.status, 409, `the add answered ${added.status}: ${JSON.stringify(added.body)}`)
		assert.match(JSON.stringify(added.body), /no certificate issuer/)
	})
} else {
	test('a domain is added, gets its certificate and serves the site over HTTPS', async () => {
		const added = await addDomain(projectRef, host.toUpperCase())
		assert.equal(added.status, 201, `the add answered ${added.status}: ${JSON.stringify(added.body)}`)
		const domain = added.body as Domain
		assert.equal(domain.host, host)
		assert.deepEqual(domain.dns, { type: 'CNAME', name: host, value: new URL(platform.sitePublicOrigin(projectRef)).hostname })

		const ready = await waitFor(`${host} is not ready`, 180, async () => {
			const found = (await domainsOf(projectRef)).find((one) => one.host === host)
			assert.ok(found !== undefined, `${host} is not listed`)
			assert.notEqual(found.state, 'failed', `${host} failed: ${found.reason}`)
			return found.state === 'ready' ? found : null
		})
		assert.equal(ready.reason, '')
		assert.notEqual(ingressOf(host), '', `no Ingress routes ${host}`)

		const marker = `domain-${randomBytes(4).toString('hex')}`
		const folder = privateDirectory('sibilla-e2e-domains-')
		writeFileSync(join(folder, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
		const deployed = sibilla(['deploy', folder, '--project', projectRef], { signedIn: signedInFor(platform.platformToken()) })
		assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)

		// Traefik picks the certificate up a moment after cert-manager wrote it.
		const page = await waitFor(`${host} does not serve the deploy`, 60, async () => {
			const answer = await served(host)
			return answer.status === 200 && answer.body.includes(marker) ? answer : null
		})
		assert.match(page.body, new RegExp(marker))
		const fallback = await fetch(`${customOrigin(host)}/a/route/of/the/app`, { headers: { Accept: 'text/html' }, signal: AbortSignal.timeout(15000) })
		assert.equal(fallback.status, 200, 'a navigation on the custom host is not the app’s shell')
		const missing = await fetch(`${customOrigin(host)}/missing.js`, { signal: AbortSignal.timeout(15000) })
		assert.equal(missing.status, 404)

		const listed = sibilla(['domains', '--project', projectRef, '--json'], { signedIn: signedInFor(platform.platformToken()) })
		assert.equal(listed.status, 0, `sibilla domains exited ${listed.status}:\n${listed.output}`)
		const document = JSON.parse(listed.stdout) as { domains: Domain[] }
		assert.ok(document.domains.some((one) => one.host === host && one.state === 'ready'), listed.stdout)
	})

	// The local CA issuer solves no challenge, so the test makes the Ingress
	// cert-manager's HTTP-01 solver would, with the Let's Encrypt issuer's priority.
	test('on port 80 a pending ACME challenge reaches its solver and everything else is redirected', async () => {
		const issuer = readFileSync(join(repoRoot, 'deploy', 'letsencrypt.yaml'), 'utf8')
		const priority = /traefik\.ingress\.kubernetes\.io\/router\.priority: "(\d+)"/.exec(issuer)?.[1]
		assert.ok(priority !== undefined, 'deploy/letsencrypt.yaml gives the solver no priority')
		const token = randomBytes(16).toString('hex')
		const challenge = `/.well-known/acme-challenge/${token}`
		const solver = 'cm-acme-http-solver-e2e'
		// The solver's backend here is the sites server, which serves a path under
		// .well-known only when the deploy has it: the site carries the answer.
		const keyAuthorization = `${token}.${randomBytes(16).toString('hex')}`
		const folder = privateDirectory('sibilla-e2e-acme-')
		writeFileSync(join(folder, 'index.html'), '<!doctype html><html><body><h1>acme</h1></body></html>')
		mkdirSync(join(folder, '.well-known', 'acme-challenge'), { recursive: true })
		writeFileSync(join(folder, '.well-known', 'acme-challenge', token), keyAuthorization)
		const deployed = sibilla(['deploy', folder, '--project', projectRef], { signedIn: signedInFor(platform.platformToken()) })
		assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)
		const created = kubectl(['apply', '-f', '-'], JSON.stringify({
			apiVersion: 'networking.k8s.io/v1',
			kind: 'Ingress',
			metadata: {
				name: solver,
				namespace: 'sibilla-system',
				annotations: { 'traefik.ingress.kubernetes.io/router.priority': priority },
			},
			spec: {
				ingressClassName: 'traefik',
				rules: [{
					host,
					http: { paths: [{ path: challenge, pathType: 'ImplementationSpecific', backend: { service: { name: 'sibilla-sites', port: { number: 80 } } } }] },
				}],
			},
		}))
		assert.equal(created.status, 0, `cannot create the solver's Ingress:\n${created.output}`)
		try {
			const plain = (name: string, path: string) =>
				fetch(`http://${name}:${platform.httpPort}${path}`, {
					headers: { Accept: 'text/html' },
					redirect: 'manual',
					signal: AbortSignal.timeout(15000),
				})
			await waitFor('the challenge does not reach the solver', 60, async () => {
				const answer = await plain(host, challenge)
				return answer.status === 200 && (await answer.text()) === keyAuthorization ? true : null
			})

			const redirected: [string, string][] = [
				[host, '/'],
				[host, '/.well-known/acme-challenge/'],
				[host, `/.well-known/acme-challenge/${randomBytes(16).toString('hex')}`],
				[`api.${platform.domain}`, challenge],
				[`api.${platform.domain}`, '/.well-known/acme-challenge/'],
			]
			for (const [name, path] of redirected) {
				const response = await plain(name, path)
				assert.ok([301, 308].includes(response.status), `http://${name}${path} answered ${response.status}, want a permanent redirect`)
				assert.match(response.headers.get('location') ?? '', new RegExp(`^https://${name.replaceAll('.', '\\.')}(:443)?${path}$`))
			}
		} finally {
			kubectl(['delete', 'ingress', '-n', 'sibilla-system', solver, '--ignore-not-found'])
		}
	})

	test('the console’s Site page shows the domain ready, with the record to copy and a link to the sign-in addresses', async () => {
		ensureChromium()
		const browser = await chromium.launch({ args: platform.browserArgs })
		try {
			const context = await browser.newContext({ ignoreHTTPSErrors: true })
			const page = await context.newPage()
			const credentials = consoleCredentials()
			await visit(page, `${platform.consolePublicUrl}/sign-in`)
			const form = page.locator('#email')
			const projects = page.locator('h1:has-text("Projects")')
			await form.or(projects).first().waitFor()
			if (await form.isVisible()) {
				await page.fill('#email', credentials.email)
				await page.fill('#password', credentials.password)
				await page.click('button[type="submit"]')
				await projects.waitFor()
			}
			await visit(page, `${platform.consolePublicUrl}/projects/${projectRef}/site`)
			const row = page.locator('.domain-list li', { hasText: host })
			await row.waitFor({ timeout: 60000 })
			const text = await row.innerText()
			assert.match(text, /ready/)
			assert.equal(await row.locator('.dns-type').innerText(), 'CNAME')
			assert.match(await row.locator('.dns-value').innerText(), new RegExp(`^${projectRef}\\.site\\.`))
			const settings = page.locator('.card:has(h2:has-text("Domains")) a', { hasText: 'sign-in addresses' })
			assert.equal(await settings.getAttribute('href'), `/projects/${projectRef}/settings`)
		} finally {
			await browser.close()
		}
	})

	test('an Ingress deleted or changed by hand is put back by the reconciler', async () => {
		const name = ingressOf(host)
		const patched = kubectl([
			'patch', 'ingress', '-n', 'sibilla-system', name, '--type', 'json',
			'-p', '[{"op":"replace","path":"/spec/rules/0/http/paths/0/backend/service/name","value":"sibilla-api"}]',
		])
		assert.equal(patched.status, 0, `cannot change the Ingress:\n${patched.output}`)
		await waitFor('the changed Ingress is not put back', 60, async () => {
			const backend = kubectl(['get', 'ingress', '-n', 'sibilla-system', name, '-o', 'jsonpath={.spec.rules[0].http.paths[0].backend.service.name}'])
			return backend.output.trim() === 'sibilla-sites' ? true : null
		})

		const deleted = kubectl(['delete', 'ingress', '-n', 'sibilla-system', name, '--wait=true'])
		assert.equal(deleted.status, 0, `cannot delete the Ingress:\n${deleted.output}`)
		await waitFor('the deleted Ingress does not come back', 60, async () => (ingressOf(host) === name ? true : null))
		await waitFor(`${host} does not serve again`, 60, async () => ((await served(host)).status === 200 ? true : null))
	})

	test('the engine’s account may write only a domain’s own Ingress in sibilla-system', () => {
		const ingress = (spec: Record<string, unknown>, name = 'sibilla-domain-0000000000000000test', extra: Record<string, string> = {}) =>
			JSON.stringify({
				apiVersion: 'networking.k8s.io/v1',
				kind: 'Ingress',
				metadata: {
					name,
					namespace: 'sibilla-system',
					labels: { 'sibilla.dev/custom-domain': 'true', 'sibilla.dev/domain-project': projectRef },
					annotations: { 'cert-manager.io/cluster-issuer': 'sibilla-local-ca', ...extra },
				},
				spec: { ingressClassName: 'traefik', ...spec },
			})
		const rule = (name: string, service = 'sibilla-sites') => ({
			host: name,
			http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: service, port: { number: 80 } } } }] },
		})
		const tls = (name: string, secret = 'sibilla-domain-0000000000000000test') => [{ hosts: [name], secretName: secret }]
		const other = `other-${randomBytes(4).toString('hex')}.localhost`

		const allowed = kubectl(['create', '--dry-run=server', '--as', engineAccount, '-f', '-'], ingress({ rules: [rule(other)], tls: tls(other) }))
		assert.equal(allowed.status, 0, `the policy refused a domain's own shape:\n${allowed.output}`)

		const refusals: [string, string][] = [
			['a platform host', ingress({ rules: [rule(`console.${platform.domain}`)], tls: tls(`console.${platform.domain}`) })],
			['another backend', ingress({ rules: [rule(other, 'sibilla-api')], tls: tls(other) })],
			['the platform’s certificate', ingress({ rules: [rule(other)], tls: tls(other, 'sibilla-tls') })],
			['a wildcard', ingress({ rules: [rule('*.example.com')], tls: tls('*.example.com') })],
			['another name', ingress({ rules: [rule(other)], tls: [{ hosts: [other], secretName: 'sneaky' }] }, 'sneaky')],
			['an annotation of its own', ingress({ rules: [rule(other)], tls: tls(other) }, undefined, { 'traefik.ingress.kubernetes.io/router.entrypoints': 'web' })],
		]
		for (const [what, manifest] of refusals) {
			const refused = kubectl(['create', '--dry-run=server', '--as', engineAccount, '-f', '-'], manifest)
			assert.notEqual(refused.status, 0, `the policy let through ${what}`)
			assert.match(refused.output, /denied|forbidden/i, `${what} was refused for another reason:\n${refused.output}`)
		}
		const platformIngress = kubectl([
			'patch', 'ingress', '-n', 'sibilla-system', 'sibilla-api', '--dry-run=server', '--as', engineAccount,
			'--type', 'merge', '-p', '{"metadata":{"labels":{"sibilla.dev/custom-domain":"true"}}}',
		])
		assert.notEqual(platformIngress.status, 0, 'the engine account could change the API’s own Ingress')
		const deletion = kubectl(['delete', 'ingress', '-n', 'sibilla-system', 'sibilla-console', '--dry-run=server', '--as', engineAccount])
		assert.notEqual(deletion.status, 0, 'the engine account could delete the console’s Ingress')
	})

	test('a second project cannot take the host, and a deleted project leaves no domain behind', async () => {
		second = (await createProject('domains-second')).projectRef
		const siteIngress = (ref: string): string =>
			kubectl(['get', 'ingress', '-n', 'sibilla-system', '-l', `sibilla.dev/site-project=${ref}`, '-o', 'jsonpath={.items[*].metadata.name}']).output.trim()
		const secondRef = second
		assert.equal(siteIngress(secondRef), `sibilla-site-${secondRef}`, 'the new project has no site Ingress')
		const taken = await addDomain(second, host)
		assert.equal(taken.status, 409, `the same host on a second project answered ${taken.status}`)
		assert.match(JSON.stringify(taken.body), /another project/)

		const own = `second-${randomBytes(4).toString('hex')}.localhost`
		const added = await addDomain(second, own)
		assert.equal(added.status, 201, `the second project's own domain answered ${added.status}: ${JSON.stringify(added.body)}`)
		await waitFor(`no Ingress routes ${own}`, 30, async () => (ingressOf(own) !== '' ? true : null))

		await deleteProject(second)
		second = null
		await waitFor(`the Ingress of ${own} outlives its project`, 60, async () => (ingressOf(own) === '' ? true : null))
		await waitFor(`the site Ingress of ${secondRef} outlives its project`, 60, async () => (siteIngress(secondRef) === '' ? true : null))
		// The host is free again: the first project takes it and lets it go.
		const again = await addDomain(projectRef, own)
		assert.equal(again.status, 201, `the freed host answered ${again.status}: ${JSON.stringify(again.body)}`)
		const removed = await apiRequest(`${domainsPath(projectRef)}/${own}`, platform.platformToken(), { method: 'DELETE' })
		assert.equal(removed.status, 204)
	})

	test('a removed domain stops answering', async () => {
		const removed = sibilla(['domains', 'remove', host, '--project', projectRef], { signedIn: signedInFor(platform.platformToken()) })
		assert.equal(removed.status, 0, `sibilla domains remove exited ${removed.status}:\n${removed.output}`)
		assert.equal((await domainsOf(projectRef)).length, 0)
		await waitFor(`no Ingress for ${host} any more`, 30, async () => (ingressOf(host) === '' ? true : null))
		// Without its Ingress the host gets Traefik's default certificate, which
		// does not name it, or, past the check, nothing that serves it.
		await waitFor(`${host} still serves the site`, 60, async () => {
			try {
				const answer = await served(host)
				return answer.status === 404 ? true : null
			} catch (error) {
				const cause = String((error as { cause?: unknown }).cause ?? error)
				return /CERT|certificate|altname/i.test(cause) ? true : null
			}
		})
	})
}
