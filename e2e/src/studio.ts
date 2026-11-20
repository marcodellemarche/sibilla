// A Studio host driven over HTTP with a cookie jar of its own: the console
// hands a ticket over, the ticket becomes a session cookie, and every request
// after that is the Studio itself.

import { spawnSync } from 'node:child_process'
import { target } from './target.ts'

// studioOrigin is the address of one project's Studio.
export function studioOrigin(ref: string): string {
	return target().studioOrigin(ref)
}

// studioPublicOrigin is the same Studio as the platform prints it in its own
// URLs, which the suite then reaches through the target's own port.
export function studioPublicOrigin(ref: string): string {
	return target().studioPublicOrigin(ref)
}

// studioPath is the path and query of a Studio URL the platform printed, which
// the suite then asks its own Studio origin for.
export function studioPath(url: string): string {
	const parsed = new URL(url)
	return `${parsed.pathname}${parsed.search}`
}

export type StudioAnswer = {
	status: number
	body: string
	location: string | null
	headers: Headers
}

// Studio is one Studio host with one cookie jar. A Studio cookie is host-only,
// so a jar per host is what a browser does too.
export class Studio {
	private cookies = new Map<string, string>()

	private readonly origin: string

	constructor(origin: string) {
		this.origin = origin
	}

	async get(path: string): Promise<StudioAnswer> {
		return this.request('GET', path)
	}

	async postJson(path: string, body: unknown, extra: Record<string, string> = {}): Promise<StudioAnswer> {
		return this.request('POST', path, JSON.stringify(body), {
			'Content-Type': 'application/json',
			...extra,
		})
	}

	cookie(name: string): string | undefined {
		return this.cookies.get(name)
	}

	private async request(
		method: string,
		path: string,
		body?: string,
		headers: Record<string, string> = {},
	): Promise<StudioAnswer> {
		const cookie = [...this.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		const response = await fetch(`${this.origin}${path}`, {
			method,
			headers: { ...headers, ...(cookie === '' ? {} : { Cookie: cookie }) },
			...(body === undefined ? {} : { body }),
			redirect: 'manual',
			signal: AbortSignal.timeout(120000),
		})
		for (const line of response.headers.getSetCookie()) {
			const pair = line.split(';')[0] ?? ''
			const index = pair.indexOf('=')
			if (index < 0) continue
			const name = pair.slice(0, index).trim()
			const value = pair.slice(index + 1).trim()
			if (value === '' || /max-age=0/i.test(line)) {
				this.cookies.delete(name)
				continue
			}
			this.cookies.set(name, value)
		}
		return { status: response.status, body: await response.text(), location: response.headers.get('location'), headers: response.headers }
	}
}

// envoyPassword reads the basic auth password the project's Envoy asks for, so a
// test can prove it never reaches the browser. It comes from the project's own
// secret, which the suite reads with kubectl the way the router test does.
export function envoyPassword(ref: string): string {
	const result = spawnSync(
		'kubectl',
		['get', 'secret', '-n', ref, `${ref}-supabase-project-envoy-auth`, '-o', 'jsonpath={.data.password}'],
		{ encoding: 'utf8', env: { ...process.env, KUBECONFIG: target().kubeconfigPath() } },
	)
	if (result.status !== 0) {
		throw new Error(`cannot read the Envoy credential of ${ref}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
	}
	const encoded = result.stdout.trim()
	if (encoded === '') throw new Error(`the Envoy credential of ${ref} is empty`)
	return Buffer.from(encoded, 'base64').toString('utf8')
}

// studioTicketPath is where the console sends a user who clicks Open Studio.
export function studioLink(ref: string): string {
	return `/projects/${ref}/studio`
}
