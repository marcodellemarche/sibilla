// A path segment is a project's ref or it is not.

/** isARef says whether a segment is a ref: 20 lower case letters and digits. */
export function isARef(segment: string): boolean {
	return /^[a-z0-9]{20}$/.test(segment)
}
