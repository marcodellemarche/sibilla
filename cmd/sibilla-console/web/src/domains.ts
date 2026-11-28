// The Site page's custom domains: what a host may be before it is sent, and why
// one is not ready.

import type { Domain } from './api.ts'

/** domainLimit is how many domains the API lets one project have. */
export const domainLimit = 5

/** normalHost is what the API stores for what a person typed: lower case, no final dot. */
export function normalHost(typed: string): string {
	return typed.trim().toLowerCase().replace(/\.$/, '')
}

/**
 * hostProblem says what is plainly wrong with a host before it is sent, or null.
 * The API has the whole rule and its own words; this only catches a pasted URL.
 */
export function hostProblem(typed: string): string | null {
	const host = normalHost(typed)
	if (host === '') return null
	if (host.includes('://') || host.includes('/')) return 'write the host alone, without https:// or a path'
	if (host.includes(':')) return 'write the host alone, without a port'
	return null
}

/** reasonOf is cert-manager's reason for a domain that is not ready, when it gave one. */
export function reasonOf(domain: Domain): string | null {
	return domain.state === 'ready' || domain.reason === '' ? null : domain.reason
}
