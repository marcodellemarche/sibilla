// What a page asks the platform, and how often. One place decides the polling
// interval of a project's status, so the overview and the menu never disagree
// about it: they read the same query.

import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ApiError, project as readProject, projects } from './api.ts'
import { pollInterval } from './poll.ts'

/** useVisible says whether the tab is showing: a hidden one asks for nothing. */
export function useVisible(): boolean {
	const [visible, setVisible] = useState(!document.hidden)
	useEffect(() => {
		const onChange = (): void => setVisible(!document.hidden)
		document.addEventListener('visibilitychange', onChange)
		return () => document.removeEventListener('visibilitychange', onChange)
	}, [])
	return visible
}

/** gone says a project is not there, or not for this person. */
export function gone(error: unknown): boolean {
	return error instanceof ApiError && error.status === 404
}

/** pollUntil is how often a query of one project asks again; a 404 stops it. */
export function pollUntil(query: { state: { data?: unknown; error?: unknown } }): number | false {
	// Also with data: a project that was there and is deleted stops being asked about.
	if (gone(query.state.error)) return false
	const status = (query.state.data as { status?: string } | undefined)?.status
	return pollInterval(status ?? 'COMING_UP', false)
}

/** useProject is one project, polled for as long as it is moving. */
export function useProject(ref: string) {
	const visible = useVisible()
	return useQuery({
		queryKey: ['project', ref],
		queryFn: () => readProject(ref),
		refetchInterval: (query) => (visible ? pollUntil(query) : false),
		// A project that is not there is not worth asking about again, and a page
		// that has data keeps it while a poll fails.
		retry: false,
	})
}

/** useProjects is the person's projects, polled with the shortest of their intervals. */
export function useProjects() {
	const visible = useVisible()
	return useQuery({
		queryKey: ['projects'],
		queryFn: projects,
		refetchInterval: (query) => {
			if (!visible) return false
			const listed = query.state.data
			if (listed === undefined || listed.length === 0) return false
			const moving = listed.some((project) => pollInterval(project.status, false) === 3000)
			return pollInterval(moving ? 'COMING_UP' : 'ACTIVE_HEALTHY', false)
		},
		retry: false,
	})
}
