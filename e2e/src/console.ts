// The console over HTTP, the way a browser would: a cookie jar, the forms as
// they are rendered, and the links read out of the pages.

import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { apiUrl, cacheDir, repoRoot } from './env.ts'

export const consoleUrl = 'http://console.sibilla.localhost:18000'

// The address the suite bootstraps. env-bootstrap writes the password and the
// address it belongs to next to the token, so the console signs in as the same
// user whose token the rest of the suite uses.
export const consoleEmail = 'sibilla-e2e@sibilla.localhost'

// consoleCredentials reads the address and the password env-bootstrap set. When
// the password file is missing it runs the bootstrap, so a suite run on a fresh
// environment needs no extra step.
export function consoleCredentials(): { email: string; password: string } {
	const read = (name: string): string => readFileSync(join(cacheDir, name), 'utf8').trim()
	try {
		return { email: read('platform-email'), password: read('platform-password') }
	} catch {
		console.log('   > no console password, running make env-bootstrap')
		const result = spawnSync('make', ['--no-print-directory', 'env-bootstrap'], {
			cwd: repoRoot,
			encoding: 'utf8',
			env: { ...process.env, EMAIL: consoleEmail },
		})
		if (result.status !== 0) {
			throw new Error(`make env-bootstrap exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		return { email: read('platform-email'), password: read('platform-password') }
	}
}

export type Answer = { status: number; body: string; location: string | null; setCookie: string[]; headers: Headers }

// Browser is a client with a cookie jar. It follows no redirect, so a test can
// see the one the console answers, and it reads a page's forms the way a person
// would: the hidden fields are carried along.
export class Browser {
	private cookies = new Map<string, string>()

	async get(path: string): Promise<Answer> {
		return this.request('GET', path)
	}

	async post(path: string, form: Record<string, string>): Promise<Answer> {
		const body = new URLSearchParams(form).toString()
		return this.request('POST', path, body)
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

	private async request(method: string, path: string, body?: string): Promise<Answer> {
		const headers: Record<string, string> = {}
		if (body !== undefined) headers['Content-Type'] = 'application/x-www-form-urlencoded'
		const cookie = [...this.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		if (cookie !== '') headers['Cookie'] = cookie

		const response = await fetch(`${consoleUrl}${path}`, {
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
	const response = await fetch(`${apiUrl}/platform/access-tokens`, {
		headers: { Authorization: `Bearer ${platformToken}` },
		signal: AbortSignal.timeout(30000),
	})
	if (response.status !== 200) throw new Error(`GET /platform/access-tokens answered ${response.status}`)
	const tokens = (await response.json()) as { name: string; revoked_at: string | null }[]
	return tokens.filter((token) => token.name === 'console' && token.revoked_at === null).length
}

// signIn signs the browser in through the form and fails with the page when it
// does not land on the organization list.
export async function signIn(browser: Browser, email: string, password: string): Promise<void> {
	const form = await browser.get('/sign-in')
	if (form.status !== 200) throw new Error(`GET /sign-in answered ${form.status}`)
	const answer = await browser.post('/sign-in', { csrf: browser.csrf(form.body), email, password })
	if (answer.status !== 303 || answer.location !== '/organizations') {
		throw new Error(`signing in answered ${answer.status} ${answer.location ?? ''}:\n${answer.body}`)
	}
}
