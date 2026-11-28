// The frame of every page of a project: the sidebar, one header and the body.
// The header keeps its place while the project is read, so switching never moves it.

import type { ReactNode } from 'react'
import type { UseQueryResult } from '@tanstack/react-query'
import { ApiError, type Project } from '../api.ts'
import { missing } from '../queries.ts'
import { backendGoing, siteOnly } from '../status.ts'
import { BackendCard } from './Backend.tsx'
import { Shell } from './Shell.tsx'
import { Notice, Status } from './ui.tsx'
import { UnknownProjectPage } from '../pages/NotFound.tsx'

type Layout = 'column' | 'section'

export function ProjectPage({
	ref,
	shown,
	page,
	layout = 'column',
	ridge = false,
	backend = false,
	tabs,
	actions,
	children,
}: {
	ref: string
	shown: UseQueryResult<Project>
	/** The page's name, the header's title. */
	page: string
	/** A section fills the window with its frame; a column scrolls. */
	layout?: Layout
	ridge?: boolean
	/** A page of the backend, which a project without one has in place of the page. */
	backend?: boolean
	tabs?: ReactNode
	actions?: ReactNode
	children: (project: Project) => ReactNode
}): ReactNode {
	// A 404 is a project that is not there, or another organization's, and a
	// deleted one is gone too while its stack goes: a page of its own.
	if (missing(shown)) return <UnknownProjectPage />
	const project = shown.data

	let body: ReactNode
	if (project === undefined && shown.isPending) {
		body = <BodySkeleton layout={layout} />
	} else if (project === undefined) {
		body = (
			<>
				<Notice kind="danger">
					{shown.error instanceof ApiError ? shown.error.message : 'the project could not be read'}
				</Notice>
				<button type="button" className="button button-secondary" onClick={() => void shown.refetch()}>
					Try again
				</button>
			</>
		)
	} else {
		body = (
			<>
				{/* A poll that fails keeps the page it has: the facts are the last ones
				    read, and the person is told the refresh did not happen. */}
				{shown.error !== null && !shown.isPlaceholderData && (
					<Notice kind="warning">
						The refresh did not happen: {shown.error instanceof ApiError ? shown.error.message : 'the console is not reachable'}.{' '}
						<button type="button" className="button button-plain" onClick={() => void shown.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				{backend && (siteOnly(project.status) || backendGoing(project.status)) ? <BackendCard project={project} /> : children(project)}
			</>
		)
	}

	return (
		<Shell ref={ref}>
			<div className={layout === 'section' ? 'section-page' : 'project-page'}>
				<ProjectHeader name={project?.name} status={project?.status} page={page} ridge={ridge} tabs={tabs} actions={actions} />
				<div className={layout === 'section' ? 'section-body' : 'project-body'}>{body}</div>
			</div>
		</Shell>
	)
}

// ProjectHeader is the one header of a project's pages. The name and the state
// are blanks of the same size until the project is known, never its ref.
function ProjectHeader({
	name,
	status,
	page,
	ridge,
	tabs,
	actions,
}: {
	name: string | undefined
	status: string | undefined
	page: string
	ridge: boolean
	tabs: ReactNode
	actions: ReactNode
}): ReactNode {
	return (
		<header className="project-header" data-ridge={ridge ? 'true' : undefined}>
			{ridge && (
				<svg className="ridge" aria-hidden="true" viewBox="0 0 1040 168" preserveAspectRatio="xMidYMax slice">
					<path className="ridge-back" d="M0 168 L0 120 L120 84 L210 110 L360 42 L470 96 L560 70 L700 128 L820 88 L930 118 L1040 92 L1040 168 Z" />
					<path className="ridge-front" d="M420 168 L560 132 L700 60 L760 30 L838 98 L872 78 L980 136 L1040 120 L1040 168 Z" />
				</svg>
			)}
			<div className="project-header-heading">
				<h1>
					{name === undefined ? (
						<span className="project-header-project skeleton" aria-hidden="true" />
					) : (
						<span className="project-header-project">{name}</span>
					)}{' '}
					<span className="project-header-page">{page}</span>
				</h1>
				{status === undefined ? <span className="skeleton skeleton-status" aria-hidden="true" /> : <Status status={status} />}
			</div>
			{tabs}
			{actions !== undefined && <div className="project-header-actions">{actions}</div>}
		</header>
	)
}

// BodySkeleton holds the body's place while the project is read: blank cards in
// a column, or the blank of a frame.
function BodySkeleton({ layout }: { layout: Layout }): ReactNode {
	return (
		<>
			<p className="visually-hidden" role="status">
				Loading
			</p>
			{layout === 'section' ? (
				<div className="skeleton skeleton-frame" aria-hidden="true" />
			) : (
				<>
					<div className="skeleton skeleton-card" aria-hidden="true" />
					<div className="skeleton skeleton-card" aria-hidden="true" />
				</>
			)}
		</>
	)
}
