// What a page asks the platform, and how often. One place decides the polling
// interval of a project's status, so the overview and the menu never disagree
// about it: they read the same query.

import { useEffect, useState } from 'react'
import { useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { ApiError, project as readProject, projects, type Project } from './api.ts'
import { pollInterval } from './poll.ts'
import { deleted } from './status.ts'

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

/** missing says a page has no project to show: not there, or deleted. */
export function missing(shown: { data?: { status: string } | undefined; error?: unknown }): boolean {
	return gone(shown.error) || (shown.data !== undefined && deleted(shown.data.status))
}

/** present is the projects a person still has: a deleted one is not listed while it goes. */
export function present(listed: Project[]): Project[] {
	return listed.filter((project) => !deleted(project.status))
}

/** pollUntil is how often a query of one project asks again; a 404 or a delete stops it. */
export function pollUntil(query: { state: { data?: unknown; error?: unknown } }): number | false {
	// Also with data: a project that was there and is deleted stops being asked about.
	const data = query.state.data as { status: string } | undefined
	if (missing({ data, error: query.state.error })) return false
	return pollInterval(data?.status ?? 'COMING_UP', false)
}

/** listedProject is a project as the list last answered it, until its own read is in. */
export function listedProject(listed: Project[] | undefined, ref: string): Project | undefined {
	return listed?.find((project) => project.ref === ref)
}

/** useProject is one project, polled for as long as it is moving. */
export function useProject(ref: string) {
	const visible = useVisible()
	const client = useQueryClient()
	return useQuery({
		queryKey: ['project', ref],
		queryFn: () => readProject(ref),
		// The list already knows the name and the status, so a page opened from the
		// switcher or the list has its header at once.
		placeholderData: () => listedProject(client.getQueryData<Project[]>(['projects']), ref),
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
		select: present,
		refetchInterval: (query) => {
			if (!visible) return false
			// The answer as it came, deleted projects in it: they are asked about until they leave.
			const listed = query.state.data
			if (listed === undefined || listed.length === 0) return false
			const moving = listed.some((project) => pollInterval(project.status, false) === 3000)
			return pollInterval(moving ? 'COMING_UP' : 'ACTIVE_HEALTHY', false)
		},
		retry: false,
	})
}

// The queries whose answer is the backend's: its keys, its settings, its
// functions and secrets, its backups and its Studio.
const backendQueries = ['keys', 'auth-config', 'secrets', 'functions', 'backups', 'studio']

/** forgetBackend drops what was read of a backend, so a new one never shows the keys of the last. */
export function forgetBackend(client: QueryClient, ref: string): void {
	for (const name of backendQueries) client.removeQueries({ queryKey: [name, ref] })
}
