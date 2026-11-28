// The Settings page's rules: the sign-in addresses as a person writes them and
// as the API keeps them, and which fields a save has to send.

import type { AuthConfig, AuthConfigChange, MailKind } from './api.ts'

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

/** mailKinds are the mails of the Mail section, in its order, with their labels. */
export const mailKinds: { kind: MailKind; label: string }[] = [
	{ kind: 'magic_link', label: 'Magic link' },
	{ kind: 'confirmation', label: 'Sign-up confirmation' },
	{ kind: 'recovery', label: 'Password reset' },
	{ kind: 'invite', label: 'Invite' },
	{ kind: 'email_change', label: 'Email change' },
]

/** MailFields is the Mail section as a person typed it: empty is the platform's default. */
export type MailFields = {
	senderEmail: string
	senderName: string
	subjects: Record<MailKind, string>
	templates: Record<MailKind, string>
}

function perKind(read: (kind: MailKind) => string): Record<MailKind, string> {
	const out = {} as Record<MailKind, string>
	for (const { kind } of mailKinds) out[kind] = read(kind)
	return out
}

/** mailFieldsOf reads the API's answer as the Mail section shows it. */
export function mailFieldsOf(config: AuthConfig): MailFields {
	return {
		senderEmail: config.smtp_admin_email ?? '',
		senderName: config.smtp_sender_name ?? '',
		subjects: perKind((kind) => config[`mailer_subjects_${kind}`] ?? ''),
		templates: perKind((kind) => config[`mailer_templates_${kind}_content`] ?? ''),
	}
}

/**
 * changedMailFields is the body of a Mail save: only what differs from the
 * API's answer, an emptied field as the empty string that clears it. The
 * sender and the subjects are one line, so they are trimmed; a template is
 * sent as written.
 */
export function changedMailFields(saved: AuthConfig, typed: MailFields): AuthConfigChange {
	const was = mailFieldsOf(saved)
	const body: AuthConfigChange = {}
	if (typed.senderEmail.trim() !== was.senderEmail) body.smtp_admin_email = typed.senderEmail.trim()
	if (typed.senderName.trim() !== was.senderName) body.smtp_sender_name = typed.senderName.trim()
	for (const { kind } of mailKinds) {
		if (typed.subjects[kind].trim() !== was.subjects[kind]) body[`mailer_subjects_${kind}`] = typed.subjects[kind].trim()
		if (typed.templates[kind] !== was.templates[kind]) body[`mailer_templates_${kind}_content`] = typed.templates[kind]
	}
	return body
}
