// Where a person lands after signing in: the page they were going to, and only
// a page of this console.

import { studioViews } from './studio.ts'

const projectPages = ['site', 'settings', 'mail', 'functions', ...studioViews.map((view) => view.path)]

/** The pages the console serves, all of them the application's own. */
const pageShapes = [
	/^\/projects$/,
	/^\/projects\/[a-z0-9]{20}$/,
	new RegExp(`^/projects/[a-z0-9]{20}/(${projectPages.join('|')})$`),
	/^\/access-tokens$/,
]

/** landingPath is the `next` of a sign-in when it is a page of this console. */
export function landingPath(next: string | null | undefined): string {
	if (!next) return '/projects'
	if (!next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return '/projects'
	if (next.includes('\\') || next.includes('%')) return '/projects'
	const path = next.split('?')[0] ?? ''
	if (!pageShapes.some((shape) => shape.test(path))) return '/projects'
	return next
}
