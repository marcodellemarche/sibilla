// The platform's addresses, from the one the server gives: every project, site
// and Studio host is a subdomain of it, and the app never invents a domain.

/** The platform the console belongs to, as the server answered it. */
export type Platform = {
	/** The address as a person writes it, e.g. https://sibilla.example.com:18443. */
	address: string
}

/** projectURL is where one project answers: https://<ref>.<domain>[:port]. */
export function projectURL(address: string, ref: string): string {
	const parsed = new URL(address)
	return `${parsed.protocol}//${ref}.${parsed.host}`
}

/** siteURL is where one project's site answers. */
export function siteURL(address: string, ref: string): string {
	const parsed = new URL(address)
	return `${parsed.protocol}//${ref}.site.${parsed.host}`
}

/** loginCommand is the first thing a person types on their machine. */
export function loginCommand(address: string): string {
	return `sibilla login --address ${address}`
}

/** commands are the three a project needs, in the order a person runs them. */
export function commands(address: string, ref: string): string[] {
	return [loginCommand(address), `sibilla link ${ref}`, 'sibilla deploy ./dist']
}
