// The backend sections of a project: each is one page of the console with the
// project's own Studio in a frame. The names are the server's, because a ticket
// is asked for by name; the paths are the console's.

export type StudioView = {
	/** The server's name of the section, which a ticket asks Studio for. */
	section: string
	/** What the section is called: the menu entry and the page's heading. */
	label: string
	/** The page's address under the project. */
	path: string
	/** What the tab of this page is called. */
	title: string
}

export const studioViews: StudioView[] = [
	{ section: 'database', label: 'Database', path: 'database', title: 'Tables' },
	{ section: 'sql', label: 'Database', path: 'database/sql', title: 'SQL' },
	{ section: 'policies', label: 'Database', path: 'database/policies', title: 'Policies' },
	{ section: 'users', label: 'Authentication', path: 'authentication', title: 'Authentication' },
	{ section: 'storage', label: 'Storage', path: 'storage', title: 'Storage' },
	{ section: 'functions', label: 'Functions', path: 'functions', title: 'Functions' },
	{ section: 'realtime', label: 'Realtime', path: 'realtime', title: 'Realtime' },
]

/** viewOf is the view a server section name names. */
export function viewOf(section: string): StudioView | undefined {
	return studioViews.find((view) => view.section === section)
}

/** tabsOf is the tabs of a page: the views that share its heading, in their order. */
export function tabsOf(view: StudioView): StudioView[] {
	return studioViews.filter((one) => one.label === view.label)
}

/** studioHandOff is the console's route that opens a section's Studio whole, in a tab. */
export function studioHandOff(ref: string, view: StudioView): string {
	return `/projects/${ref}/studio?section=${encodeURIComponent(view.section)}`
}
