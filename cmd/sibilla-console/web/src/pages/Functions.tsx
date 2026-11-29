// A project's functions, as the API keeps them: what the CLI deployed, with
// each one's version and last deploy.

import type { ReactNode } from 'react'
import { useParams } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { ApiError, projectFunctions, type EdgeFunction } from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import { useProject } from '../queries.ts'
import { isARef } from '../ref.ts'
import { healthy } from '../status.ts'
import { useTitle } from '../useTitle.ts'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { CopyButton, Notice, Status } from '../components/ui.tsx'
import { UnknownProjectPage } from './NotFound.tsx'

export function FunctionsPage(): ReactNode {
	const { ref = '' } = useParams()
	if (!isARef(ref)) return <UnknownProjectPage />
	return <Functions key={ref} ref={ref} />
}

function Functions({ ref }: { ref: string }): ReactNode {
	const shown = useProject(ref)
	const usable = healthy(shown.data?.status ?? '')
	const listed = useQuery({
		queryKey: ['functions', ref],
		queryFn: () => projectFunctions(ref),
		enabled: usable,
		refetchInterval: 30000,
		refetchOnWindowFocus: 'always',
		retry: false,
	})
	useTitle(shown.data === undefined ? 'Functions' : `Functions of ${shown.data.name}`)

	return (
		<ProjectPage ref={ref} shown={shown} page="Functions" backend>
			{(project) =>
				!healthy(project.status) ? (
					<Notice kind="info">
						The functions are here once the project is healthy: it is <Status status={project.status} />.
					</Notice>
				) : (
					<section className="card">
						<h2>Functions</h2>
						{listed.isError && (
							<Notice kind="danger">
								{listed.error instanceof ApiError ? listed.error.message : 'the functions could not be read'}{' '}
								<button type="button" className="button button-plain" onClick={() => void listed.refetch()}>
									Try again
								</button>
							</Notice>
						)}
						{listed.data !== undefined && <FunctionList functions={listed.data} />}
						<div className="command-row">
							{[`sibilla link ${ref}`, 'sibilla functions deploy'].map((command) => (
								<div className="code-block" key={command}>
									<span>{command}</span>
									<CopyButton value={command} label="Copy" />
								</div>
							))}
						</div>
					</section>
				)
			}
		</ProjectPage>
	)
}

function FunctionList({ functions }: { functions: EdgeFunction[] }): ReactNode {
	if (functions.length === 0) return <p className="muted">No functions yet.</p>
	const now = new Date()
	return (
		<ul className="item-list">
			{functions.map((one) => {
				const deployed = new Date(one.updated_at).toISOString()
				return (
					<li key={one.slug}>
						<span className="mono item-name">{one.slug}</span>
						<span className="item-facts">
							<span>version {one.version}</span>
							<time className="muted" dateTime={deployed} title={utcTime(deployed)}>
								{relativeTime(deployed, now)}
							</time>
						</span>
					</li>
				)
			})}
		</ul>
	)
}
