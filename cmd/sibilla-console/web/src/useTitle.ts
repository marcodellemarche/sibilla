// The browser tab's title, which is the page's own.

import { useEffect } from 'react'

/** useTitle sets `<page> · Sibilla`. */
export function useTitle(page: string): void {
	useEffect(() => {
		document.title = `${page} · Sibilla`
	}, [page])
}
