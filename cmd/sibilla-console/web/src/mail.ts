// The mail page's preview: a template with sample data in place of GoTrue's.
// The console server answers it as a sandboxed document that loads nothing.

import type { MailKind } from './api.ts'

/** sampleData is what a mail's fields read in the preview. */
export function sampleData(siteURL: string): Record<string, string> {
	const site = siteURL === '' ? 'https://app.example.com' : siteURL.replace(/\/$/, '')
	return {
		ConfirmationURL: `${site}/auth/v1/verify?token=8f3c2a&type=magiclink`,
		Token: '123456',
		TokenHash: '8f3c2a9d41b7e0c5',
		SiteURL: site,
		RedirectTo: site,
		Email: 'person@example.com',
		NewEmail: 'new.address@example.com',
	}
}

/** fill puts the sample data in place of `{{ .Field }}`; anything else is left as written. */
export function fill(template: string, data: Record<string, string>): string {
	return template.replace(/\{\{-?\s*\.([A-Za-z]+)\s*-?\}\}/g, (whole, field: string) => data[field] ?? whole)
}

/** previewDocument is the template as the preview frame shows it. */
export function previewDocument(template: string, data: Record<string, string>): string {
	return `<!doctype html><html><head><meta charset="utf-8"></head><body>${fill(template, data)}</body></html>`
}

/** mailPath is the address of one mail of the mail page. */
export function mailPath(ref: string, kind: MailKind): string {
	return `/projects/${ref}/mail?mail=${kind}`
}
