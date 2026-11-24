// The platform's addresses, from the one the server gives: every project is a
// subdomain of it, and the app never invents a domain.

/** projectURL is where one project answers: https://<ref>.<domain>[:port]. */
export function projectURL(address: string, ref: string): string {
	const parsed = new URL(address)
	return `${parsed.protocol}//${ref}.${parsed.host}`
}

/** loginCommand is the first thing a person types on their machine. */
export function loginCommand(address: string): string {
	return `sibilla login --address ${address}`
}

/** commands are the three a project needs, in the order a person runs them. */
export function commands(ref: string): string[] {
	return [`sibilla link ${ref}`, 'sibilla db push --remote', 'sibilla deploy ./dist']
}
