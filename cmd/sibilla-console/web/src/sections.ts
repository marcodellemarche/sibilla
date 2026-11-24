// The project's menu: what each entry is called, whether it is a page of ours, a
// page the console still renders, or a Studio page in a tab of its own.

export type SectionKind = 'app' | 'server' | 'studio'

export type Section = {
	/** The name in the menu. */
	label: string
	/** The path under /projects/{ref}/ that shows it. */
	slug: string
	kind: SectionKind
	/** The Studio page it opens, for a studio entry only. */
	studio: string | null
}

export type MenuGroup = { label: string; sections: Section[] }

export const menu: MenuGroup[] = [
	{
		label: 'App',
		sections: [
			{ label: 'Overview', slug: '', kind: 'app', studio: null },
			{ label: 'Site', slug: 'site', kind: 'server', studio: null },
		],
	},
	{
		label: 'Backend',
		sections: [
			{ label: 'Database', slug: 'database', kind: 'studio', studio: '/project/default/editor' },
			{ label: 'Authentication', slug: 'authentication', kind: 'studio', studio: '/project/default/auth/users' },
			{ label: 'Storage', slug: 'storage', kind: 'studio', studio: '/project/default/storage/files' },
			{ label: 'Functions', slug: 'functions', kind: 'studio', studio: '/project/default/functions' },
			{ label: 'Realtime', slug: 'realtime', kind: 'studio', studio: '/project/default/realtime/inspector' },
		],
	},
]

/** everySection is the menu's sections in one list. */
export function everySection(): Section[] {
	return menu.flatMap((group) => group.sections)
}

/** sectionFor is the menu entry of a path under /projects/{ref}/, if it has one. */
export function sectionFor(slug: string): Section | undefined {
	return everySection().find((section) => section.slug === slug)
}

/** pagePath is the address of a section of one project. */
export function pagePath(ref: string, section: Section): string {
	return section.slug === '' ? `/projects/${ref}` : `/projects/${ref}/${section.slug}`
}

/** studioPath is the Studio page a section opens, or null for a page of ours. */
export function studioPath(slug: string): string | null {
	return sectionFor(slug)?.studio ?? null
}
