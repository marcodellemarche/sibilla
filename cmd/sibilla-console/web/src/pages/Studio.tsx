// A backend section: Studio in a frame, with the section's name, its tabs and the
// two ways out. Only the frame's `load` arrives here, and a ticket works once.

import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { ApiError, studioAddress } from '../api.ts'
import { isARef } from '../ref.ts'
import { backendGoing, healthy, siteOnly } from '../status.ts'
import { useProject } from '../queries.ts'
import { studioHandOff, tabsOf, viewOf, type StudioView } from '../studio.ts'
import { useTitle } from '../useTitle.ts'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { Notice, Status } from '../components/ui.tsx'

// LOAD_TIMEOUT is how long a frame may stay silent before the page says so. A
// Studio page takes a few seconds, and one that has not loaded in thirty is not
// going to.
const LOAD_TIMEOUT = 30000

// The tour has no Studio: each section is a still of a real run, which is also
// what its "Open in Studio" opens.
const demo = import.meta.env.MODE === 'demo'
const stillOf = (view: StudioView): string => `${import.meta.env.BASE_URL}studio/${view.section}.png`
const handOff = (ref: string, view: StudioView): string => (demo ? stillOf(view) : studioHandOff(ref, view))

export function StudioPage({ section }: { section: string }): ReactNode {
	const { ref = '' } = useParams()
	const view = viewOf(section)
	if (!isARef(ref) || view === undefined) return <UnknownProjectPage />
	return <StudioViewPage key={ref} ref={ref} view={view} />
}

function StudioViewPage({ ref, view }: { ref: string; view: StudioView }): ReactNode {
	const shown = useProject(ref)
	const status = shown.data?.status ?? ''
	const usable = healthy(status)
	const backendless = siteOnly(status) || backendGoing(status)
	// asked counts the mounts, so "Reload" is a new frame with a new ticket and
	// never the same spent one.
	const [asked, setAsked] = useState(0)
	const address = useQuery({
		queryKey: ['studio', ref, view.section, asked],
		queryFn: () => studioAddress(ref, view.section),
		// A frame over a project that is not healthy is not worth asking for.
		enabled: usable,
		// The address is a one-time ticket: it is read once and never again, or a
		// second read would spend the ticket the first frame is loading with.
		staleTime: Infinity,
		gcTime: 0,
		retry: false,
	})
	useTitle(shown.data === undefined ? view.title : `${view.title} of ${shown.data.name}`)

	const reload = (): void => setAsked((was) => was + 1)
	const tabs = tabsOf(view)

	return (
		<ProjectPage
			ref={ref}
			shown={shown}
			page={view.label}
			backend
			layout="section"
			tabs={
				!backendless && tabs.length > 1 ? (
					<nav className="section-tabs" aria-label={`${view.label} pages`}>
						{tabs.map((tab) => (
							<Link
								key={tab.path}
								className="section-tab"
								to={`/projects/${ref}/${tab.path}`}
								aria-current={tab.section === view.section ? 'page' : undefined}
							>
								{tab.title}
							</Link>
						))}
					</nav>
				) : undefined
			}
			actions={
				backendless ? undefined : (
					<>
						<button type="button" className="button button-secondary" onClick={reload} disabled={!usable}>
							Reload
						</button>
						{usable ? (
							<a className="button button-secondary" href={handOff(ref, view)} target="_blank" rel="noreferrer">
								Open in Studio<span className="visually-hidden">, in a new tab</span>
							</a>
						) : (
							<span className="button button-secondary" aria-disabled="true">
								Open in Studio
							</span>
						)}
					</>
				)
			}
		>
			{(project) =>
				!healthy(project.status) ? (
					<Notice kind="info">
						The backend opens once the project is healthy: it is <Status status={project.status} />. This page opens by
						itself when it is.
					</Notice>
				) : address.isError ? (
					<>
						<Notice kind="danger">
							{address.error instanceof ApiError ? address.error.message : 'the Studio address could not be read'}
						</Notice>
						<div className="section-actions">
							<button type="button" className="button button-secondary" onClick={reload}>
								Try again
							</button>
							<a className="button button-secondary" href={handOff(ref, view)}>
								Open in Studio
							</a>
						</div>
					</>
				) : address.data === undefined ? (
					<div className="studio-frame">
						<p className="studio-opening" role="status">
							Studio is opening…
						</p>
					</div>
				) : demo ? (
					<div className="studio-still">
						<img src={stillOf(view)} alt={`${view.title} of this project, in Studio`} />
					</div>
				) : (
					<StudioFrame key={`${address.data}-${asked}`} ref={ref} view={view} url={address.data} onReload={reload} />
				)
			}
		</ProjectPage>
	)
}

// StudioFrame is Studio itself: one frame, titled, with a line while it loads
// and a way out when it never does.
function StudioFrame({
	ref,
	view,
	url,
	onReload,
}: {
	ref: string
	view: StudioView
	url: string
	onReload: () => void
}): ReactNode {
	const [loaded, setLoaded] = useState(false)
	const [late, setLate] = useState(false)

	// A frame that says nothing in thirty seconds is a frame that is not coming:
	// the page says so, with the two things a person can do about it.
	const giveUp = useCallback(() => setLate(true), [])
	useEffect(() => {
		if (loaded) return
		const timer = setTimeout(giveUp, LOAD_TIMEOUT)
		return () => clearTimeout(timer)
	}, [loaded, giveUp])

	return (
		<div className="studio-frame">
			{late && !loaded && (
				<Notice kind="warning">
					Studio did not answer in {LOAD_TIMEOUT / 1000} seconds. It may still be starting.{' '}
					<button type="button" className="button button-plain" onClick={onReload}>
						Reload
					</button>{' '}
					or{' '}
					<a href={handOff(ref, view)} target="_blank" rel="noreferrer">
						open it in Studio
					</a>
					.
				</Notice>
			)}
			<iframe
				className="studio-iframe"
				src={url}
				title={`${view.title} of this project, in Studio`}
				onLoad={() => setLoaded(true)}
			/>
			{/* Above the frame and out of the way of a finger: it is a line, not a
			    cover, and it is gone the moment Studio answers. */}
			{!loaded && (
				<p className="studio-opening" role="status">
					Studio is opening…
				</p>
			)}
		</div>
	)
}
