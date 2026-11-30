// Every call the console makes goes through `fetch`, so a `fetch` of our own
// answers it from the made-up platform. No service worker: it needs a secure origin and a second load.

import { DemoPlatform } from './platform.ts'

// Long enough that a page shows its loading state for a moment, as it does
// against a real platform.
const latency = 150

export function installDemoPlatform(): void {
	const platform = new DemoPlatform()

	window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
		const address = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
		const path = new URL(address, window.location.href)
		if (path.origin !== window.location.origin || !/^\/(_console|api)\//.test(path.pathname)) {
			throw new TypeError(`the tour answers the console's own routes only, not ${address}`)
		}
		const method = (init?.method ?? 'GET').toUpperCase()
		const body = typeof init?.body === 'string' ? (JSON.parse(init.body) as unknown) : undefined

		await wait(latency, init?.signal ?? null)
		const answer = platform.handle(method, `${path.pathname}${path.search}`, body)
		if (answer.text !== undefined) {
			return new Response(answer.text, { status: answer.status, headers: { 'Content-Type': 'text/plain' } })
		}
		if (answer.body === undefined || answer.status === 204) return new Response(null, { status: answer.status })
		return new Response(JSON.stringify(answer.body), {
			status: answer.status,
			headers: { 'Content-Type': 'application/json' },
		})
	}
}

function wait(ms: number, signal: AbortSignal | null): Promise<void> {
	return new Promise((resolve, reject) => {
		const timer = setTimeout(resolve, ms)
		signal?.addEventListener('abort', () => {
			clearTimeout(timer)
			reject(signal.reason)
		})
	})
}
