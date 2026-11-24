// The console over HTTP, the way its application calls it: a cookie jar, the
// JSON routes with the Origin and the forgery token, and the pages that are
// still forms.

import { target } from './target.ts'

// consoleCredentials is the address and the password the console signs in with:
// the suite's own user, bootstrapped on the first run.
export function consoleCredentials(): { email: string; password: string } {
	return target().consoleCredentials()
}

export type Answer = { status: number; body: string; location: string | null; setCookie: string[]; headers: Headers }

// Browser is a client with a cookie jar. It follows no redirect, so a test can
// see the one the console answers, and it reads a page's forms the way a person
// would: the hidden fields are carried along.
export class Browser {
	private cookies = new Map<string, string>()

	// csrfToken is what the application sends on every write, read from the
	// session's route the way the application reads it at start-up.
	private csrfToken = ''

	async get(path: string): Promise<Answer> {
		return this.request('GET', path)
	}

	// post sends a form, the way the pages that keep their templates take one.
	async post(path: string, form: Record<string, string>): Promise<Answer> {
		const body = new URLSearchParams(form).toString()
		return this.request('POST', path, body, 'application/x-www-form-urlencoded')
	}

	// call sends a JSON call of the application's own routes, with the Origin and
	// the forgery token a browser would send. A test that proves the Origin check
	// can fail names another one.
	async call(method: string, path: string, body?: unknown, origin = target().consolePublicUrl): Promise<Answer> {
		// The origin the console compares against is its own public URL, which is
		// what a browser sends: on the VM the suite reaches it on a forwarded port.
		const headers: Record<string, string> = { Origin: origin }
		if (this.csrfToken !== '') headers['X-Sibilla-CSRF'] = this.csrfToken
		return this.request(method, path, body === undefined ? undefined : JSON.stringify(body), 'application/json', headers)
	}

	// session reads who is signed in and keeps the forgery token every write
	// carries.
	async session(): Promise<{ email: string; csrf: string; platform: string }> {
		const answer = await this.get('/_console/session')
		if (answer.status !== 200) throw new Error(`GET /_console/session answered ${answer.status}:\n${answer.body}`)
		const session = JSON.parse(answer.body) as { email: string; csrf: string; platform: string }
		this.csrfToken = session.csrf
		return session
	}

	// csrf reads the forgery token of the first form on a page.
	csrf(body: string): string {
		const match = /name="csrf" value="([^"]+)"/.exec(body)
		const token = match?.[1]
		if (token === undefined) throw new Error(`the page carries no forgery token:\n${body}`)
		return token
	}

	// link reads the first href that matches, for a test that follows a link the
	// page rendered instead of building the path itself.
	link(body: string, pattern: RegExp): string {
		const found = pattern.exec(body)?.[1]
		if (found === undefined) throw new Error(`no link matching ${String(pattern)} in:\n${body}`)
		return found
	}

	cookie(name: string): string | undefined {
		return this.cookies.get(name)
	}

	private async request(
		method: string,
		path: string,
		body?: string,
		contentType = 'application/x-www-form-urlencoded',
		extra: Record<string, string> = {},
	): Promise<Answer> {
		const headers: Record<string, string> = { ...extra }
		if (body !== undefined) headers['Content-Type'] = contentType
		const cookie = [...this.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		if (cookie !== '') headers['Cookie'] = cookie

		const response = await fetch(`${target().consoleUrl}${path}`, {
			method,
			headers,
			...(body === undefined ? {} : { body }),
			redirect: 'manual',
			signal: AbortSignal.timeout(30000),
		})
		const setCookie = response.headers.getSetCookie()
		for (const line of setCookie) {
			const pair = line.split(';')[0] ?? ''
			const index = pair.indexOf('=')
			if (index < 0) continue
			const name = pair.slice(0, index).trim()
			const value = pair.slice(index + 1).trim()
			// A cleared cookie is Max-Age=0; the jar forgets it.
			if (value === '' || /max-age=0/i.test(line)) {
				this.cookies.delete(name)
				continue
			}
			this.cookies.set(name, value)
		}
		return {
			status: response.status,
			body: await response.text(),
			location: response.headers.get('location'),
			setCookie,
			headers: response.headers,
		}
	}
}

// liveConsoleTokens counts the user's console tokens that are not revoked yet,
// read through the platform API with the suite's own token. Signing in adds one
// and signing out must take it away, which is how a test sees the revoke.
export async function liveConsoleTokens(platformToken: string): Promise<number> {
	const response = await fetch(`${target().apiUrl}/platform/access-tokens`, {
		headers: { Authorization: `Bearer ${platformToken}` },
		signal: AbortSignal.timeout(30000),
	})
	if (response.status !== 200) throw new Error(`GET /platform/access-tokens answered ${response.status}`)
	const tokens = (await response.json()) as { name: string; revoked_at: string | null }[]
	return tokens.filter((token) => token.name === 'console' && token.revoked_at === null).length
}

// signIn signs the browser in the way the application does, and keeps the
// forgery token of the session it was given.
export async function signIn(browser: Browser, email: string, password: string): Promise<void> {
	const answer = await browser.call('POST', '/_console/sign-in', { email, password })
	if (answer.status !== 200) {
		throw new Error(`signing in answered ${answer.status}:\n${answer.body}`)
	}
	await browser.session()
}
