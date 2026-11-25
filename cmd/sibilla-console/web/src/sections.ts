// The project's menu: what each entry is called and which page of the console it
// is. The backend entries are pages of the application, each with Studio in a
// frame; a section's name is the server's, because a ticket is asked for by name.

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
			{ label: 'Storage', slug: 'storage', kind: 'studio' },
			{ label: 'Functions', slug: 'functions', kind: 'studio' },
			{ label: 'Realtime', slug: 'realtime', kind: 'studio' },
		],
	},
]

/** pagePath is the address of a section of one project. */
export function pagePath(ref: string, section: Section): string {
	return section.slug === '' ? `/projects/${ref}` : `/projects/${ref}/${section.slug}`
}

/** studioHandOff is the console's route that opens a section's Studio whole, in a tab. */
export function studioHandOff(ref: string, section: Section): string {
	return `/projects/${ref}/studio?section=${encodeURIComponent(section.slug)}`
}
