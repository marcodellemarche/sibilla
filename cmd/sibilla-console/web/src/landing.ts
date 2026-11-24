// Where a person lands after signing in: the page they were going to, and only
// a page of the console.

/** The pages the console serves: the application's own, and the ones it renders. */
const pageShapes = [
	/^\/projects$/,
	/^\/projects\/[a-z0-9]{20}$/,
	/^\/projects\/[a-z0-9]{20}\/site$/,
	/^\/access-tokens$/,
]

/**
 * isServerPage says whether the console's Go server renders the page, which the
 * router does not own: landing there is a full navigation, not a route.
 */
export function isServerPage(path: string): boolean {
	const only = path.split('?')[0] ?? ''
	return only === '/access-tokens' || /^\/projects\/[a-z0-9]{20}\/site$/.test(only)
}

/** landingPath is the `next` of a sign-in when it is a page of this console. */
export function landingPath(next: string | null | undefined): string {
	if (!next) return '/projects'
	if (!next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return '/projects'
	if (next.includes('\\') || next.includes('%')) return '/projects'
	const path = next.split('?')[0] ?? ''
	if (!pageShapes.some((shape) => shape.test(path))) return '/projects'
	return next
}
