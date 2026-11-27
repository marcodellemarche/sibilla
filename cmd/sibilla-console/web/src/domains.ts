// The Site page's custom domains: what a host may be before it is sent, the
// record to set, and what a ready domain still needs to sign in from it.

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

/** dnsRecord is the record to set, the way a DNS provider's form asks for it. */
export function dnsRecord(domain: Domain): string {
	return `${domain.dns.name} ${domain.dns.type} ${domain.dns.value}`
}

/** signInAddress is what the allow list needs for a sign-in link to land on the domain. */
export function signInAddress(domain: Domain): string {
	return `${domain.url}/**`
}

/** stateLine is the words next to a domain's state: why it is not ready, when it is not. */
export function stateLine(domain: Domain): string | null {
	if (domain.state === 'ready') return null
	if (domain.reason !== '') return domain.reason
	return domain.state === 'waiting' ? 'waiting for the DNS record and the certificate' : 'the certificate could not be issued'
}
