// The project's menu: what each entry is called and which section of the
// console it is. A section's name is the server's, because it is the name the
// Studio hand-off takes; the application knows no Studio path of its own.

export type SectionKind = 'overview' | 'server' | 'studio'

export type Section = {
	/** The name in the menu. */
	label: string
	/** The section's name, which the server knows: `site`, `users`, ... */
	slug: string
	kind: SectionKind
}

export type MenuGroup = { label: string; sections: Section[] }

export const menu: MenuGroup[] = [
	{
		label: 'App',
		sections: [
			{ label: 'Overview', slug: '', kind: 'overview' },
			{ label: 'Site', slug: 'site', kind: 'server' },
		],
	},
	{
		label: 'Backend',
		sections: [
			{ label: 'Database', slug: 'database', kind: 'studio' },
			{ label: 'Authentication', slug: 'users', kind: 'studio' },
			{ label: 'Storage', slug: 'storage', kind: 'studio' },
			{ label: 'Functions', slug: 'functions', kind: 'studio' },
			{ label: 'Realtime', slug: 'realtime', kind: 'studio' },
		],
	},
]

/** everySection is the menu's sections in one list. */
export function everySection(): Section[] {
	return menu.flatMap((group) => group.sections)
}

/** pagePath is the address of a section of one project. */
export function pagePath(ref: string, section: Section): string {
	return section.slug === '' ? `/projects/${ref}` : `/projects/${ref}/${section.slug}`
}

/** studioPath is the console's route that hands the browser to a section's Studio. */
export function studioPath(ref: string, section: Section): string {
	return `/projects/${ref}/studio?section=${encodeURIComponent(section.slug)}`
}
