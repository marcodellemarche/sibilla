// HTTPS on every public host (decision 0018): each host presents a certificate
// the target's CA verifies for that exact name, port 80 only redirects, and the
// console's session cookie is Secure.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { connect, type PeerCertificate } from 'node:tls'
import test from 'node:test'
import { Browser, consoleCredentials } from '../src/console.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

// peerCertificate opens TLS to the host on the suite's HTTPS port, trusting
// only the target's CA, and answers whether the name verified.
function peerCertificate(host: string): Promise<{ authorized: boolean; error: string; certificate: PeerCertificate }> {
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
			resolve({
				authorized: socket.authorized,
				error: String(socket.authorizationError ?? ''),
				certificate: socket.getPeerCertificate(),
			})
			socket.end()
		})
		socket.once('error', reject)
	})
}

test('every public host presents a certificate the CA verifies for its name', async () => {
	const { domain } = target()
	const { projectRef } = suiteContext()
	const hosts = [`api.${domain}`, `console.${domain}`, `${projectRef}.${domain}`, `${projectRef}.studio.${domain}`]
	for (const host of hosts) {
		// A project's certificate can be issued a little after the project is up.
		let last = { authorized: false, error: '', certificate: {} as PeerCertificate }
		for (let attempt = 0; attempt < 30 && !last.authorized; attempt++) {
			last = await peerCertificate(host)
			if (!last.authorized) await new Promise((resolve) => setTimeout(resolve, 2000))
		}
		assert.ok(last.authorized, `${host} presented a certificate that does not verify: ${last.error}, names ${last.certificate.subjectaltname}`)
	}
})

test('port 80 answers with a permanent redirect to HTTPS', async () => {
	const { domain, httpPort } = target()
	const response = await fetch(`http://api.${domain}:${httpPort}/healthz`, {
		redirect: 'manual',
		signal: AbortSignal.timeout(15000),
	})
	assert.ok([301, 308].includes(response.status), `plain HTTP answered ${response.status}, want a permanent redirect`)
	const location = response.headers.get('location') ?? ''
	assert.match(location, new RegExp(`^https://api\\.${domain.replaceAll('.', '\\.')}(:443)?/healthz$`), `the redirect goes to ${location}`)
})

test('the console session cookie is Secure', async () => {
	const browser = new Browser()
	const { email, password } = consoleCredentials()
	const form = await browser.get('/sign-in')
	assert.equal(form.status, 200, `GET /sign-in answered ${form.status}`)
	const answer = await browser.post('/sign-in', { csrf: browser.csrf(form.body), email, password })
	const session = answer.setCookie.find((line) => line.startsWith('sibilla_session='))
	assert.ok(session !== undefined, `signing in set no session cookie: ${JSON.stringify(answer.setCookie)}`)
	assert.match(session, /;\s*Secure(;|$)/i, `the session cookie is not Secure: ${session}`)
})
