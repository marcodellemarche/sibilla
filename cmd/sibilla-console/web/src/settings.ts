// The Settings page's rules: the sign-in addresses as a person writes them and
// as the API keeps them, and which fields a save has to send.

/** AuthConfig is what GET and PATCH /v1/projects/{ref}/config/auth answer. */
export type AuthConfig = { site_url: string; uri_allow_list: string }

/** AuthFields is what a person typed, before it is an API's body. */
export type AuthFields = { siteURL: string; allowList: string }

/** fieldsOf reads the API's answer as the page shows it: one address per line. */
export function fieldsOf(config: AuthConfig): AuthFields {
	return { siteURL: config.site_url, allowList: allowListLines(config.uri_allow_list) }
}

/** allowListLines is the API's comma-separated string as one address per line. */
export function allowListLines(list: string): string {
	return list
		.split(',')
		.map((entry) => entry.trim())
		.filter((entry) => entry !== '')
		.join('\n')
}

/**
 * allowListString is the lines a person wrote as the API's one string. A comma
 * separates too, since the API reads one as a separator wherever it is.
 */
export function allowListString(lines: string): string {
	return lines
		.split(/[\n,]/)
		.map((line) => line.trim())
		.filter((line) => line !== '')
		.join(',')
}

/**
 * changedFields is the body of a save: only the fields whose value differs from
 * what the API answered, so a save never rewrites a setting nobody touched.
 */
export function changedFields(saved: AuthConfig, typed: AuthFields): { site_url?: string; uri_allow_list?: string } {
	const body: { site_url?: string; uri_allow_list?: string } = {}
	if (typed.siteURL.trim() !== saved.site_url) body.site_url = typed.siteURL.trim()
	const list = allowListString(typed.allowList)
	if (list !== allowListString(allowListLines(saved.uri_allow_list))) body.uri_allow_list = list
	return body
}

/** hasChanges says whether a save would send anything. */
export function hasChanges(saved: AuthConfig, typed: AuthFields): boolean {
	return Object.keys(changedFields(saved, typed)).length > 0
}

/** applying is what a page says after a save, since the change takes a minute. */
export const applying = 'Saved. The project restarts its sign-in with the new settings, which takes about a minute.'

/** addSecretName is the name a secret's dialog has to be given to be written. */
export function aSecretName(name: string): boolean {
	return /^[A-Za-z_][A-Za-z0-9_]*$/.test(name)
}

/** secretNames is the names of a project's secrets, in the order the API answers them. */
export function secretNames(secrets: { name: string }[]): string[] {
	return secrets.map((secret) => secret.name)
}
