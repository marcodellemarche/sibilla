// The project's menu: what each entry is called and which page of the console it
// is. A Studio entry's name is the server's, because a ticket is asked for by name.

import { siteOnly } from './status.ts'

export type SectionKind = 'page' | 'studio'

export type Section = {
	/** The name in the menu. */
	label: string
	/** The section's name, which the server knows: `site`, `users`, ... */
	slug: string
	kind: SectionKind
}

type MenuGroup = { label: string; sections: Section[] }

export const menu: MenuGroup[] = [
	{
		label: 'App',
		sections: [
			{ label: 'Overview', slug: '', kind: 'page' },
			{ label: 'Site', slug: 'site', kind: 'page' },
		],
	},
	{
		label: 'Backend',
		sections: [
			{ label: 'Database', slug: 'database', kind: 'studio' },
			{ label: 'Authentication', slug: 'authentication', kind: 'studio' },
			{ label: 'Mail', slug: 'mail', kind: 'page' },
			{ label: 'Storage', slug: 'storage', kind: 'studio' },
			{ label: 'Functions', slug: 'functions', kind: 'page' },
			{ label: 'Realtime', slug: 'realtime', kind: 'studio' },
		],
	},
	{
		label: 'Project',
		sections: [{ label: 'Settings', slug: 'settings', kind: 'page' }],
	},
]

/** menuFor is the menu of a project in a status: one with no backend has no Backend group. */
export function menuFor(status: string): MenuGroup[] {
	return siteOnly(status) ? menu.filter((group) => group.label !== 'Backend') : menu
}

/** pagePath is the address of a section of one project. */
export function pagePath(ref: string, section: Section): string {
	return section.slug === '' ? `/projects/${ref}` : `/projects/${ref}/${section.slug}`
}

/** switchedPath is the same page of another project, so switching keeps the section. */
export function switchedPath(pathname: string, from: string, to: string): string {
	const prefix = `/projects/${from}`
	if (pathname !== prefix && !pathname.startsWith(`${prefix}/`)) return `/projects/${to}`
	return `/projects/${to}${pathname.slice(prefix.length)}`
}
