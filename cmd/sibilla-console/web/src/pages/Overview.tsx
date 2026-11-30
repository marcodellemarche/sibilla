// A project's overview: its status, its site, the key an app is configured with
// and the commands that carry it, or Add backend when it has none. Deleting is
// on the settings page.

import { Fragment, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { useQuery, type UseQueryResult } from '@tanstack/react-query'
import { ApiError, projectBackups, projectKeys, projectSite, publishableKey, type Backups, type Project, type Site } from '../api.ts'
import { backupSummary } from '../backups.ts'
import { relativeTime } from '../format.ts'
import { projectURL } from '../platform.ts'
import { isARef } from '../ref.ts'
import { commands } from '../platform.ts'
import { backendGoing, healthy, siteOnly, siteOpen } from '../status.ts'
import { useSession } from '../session.tsx'
import { useProject } from '../queries.ts'
import { contentOf, serving } from '../site.ts'
import { useTitle } from '../useTitle.ts'
import { BackendCard } from '../components/Backend.tsx'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { CopyButton, Notice } from '../components/ui.tsx'

export function OverviewPage(): ReactNode {
	const { ref = '' } = useParams()
	// A segment that is not a ref is not a project's page, and no request is sent
	// for it: the proxy would only refuse the path.
	if (!isARef(ref)) return <UnknownProjectPage />
	return <Overview key={ref} ref={ref} />
}

function Overview({ ref }: { ref: string }): ReactNode {
	const { session } = useSession()
	const shown = useProject(ref)
	const status = shown.data?.status ?? ''

	const keys = useQuery({ queryKey: ['keys', ref], queryFn: () => projectKeys(ref), enabled: healthy(status), retry: false })
	const site = useQuery({ queryKey: ['site', ref], queryFn: () => projectSite(ref), enabled: siteOpen(status), retry: false })
	const backups = useQuery({
		queryKey: ['backups', ref],
		queryFn: () => projectBackups(ref),
		enabled: healthy(status),
		retry: false,
		refetchInterval: 30000,
	})
	useTitle(shown.data?.name ?? 'Project')

	const visit = site.data !== undefined && serving(site.data) ? site.data.url : null
	return (
		<ProjectPage
			ref={ref}
			shown={shown}
			page="Overview"
			ridge
			actions={
				visit === null ? undefined : (
					<a className="button button-primary" href={visit} target="_blank" rel="noreferrer">
						Visit site
					</a>
				)
			}
		>
			{(project) => (
				<OverviewBody
					project={project}
					keys={keys}
					site={site}
					backups={backups}
					url={projectURL(session?.platform ?? '', project.ref)}
				/>
			)}
		</ProjectPage>
	)
}

function OverviewBody({
	project,
	keys,
	site,
	backups,
	url,
}: {
	project: Project
	keys: UseQueryResult<Awaited<ReturnType<typeof projectKeys>>>
	site: UseQueryResult<Site>
	backups: UseQueryResult<Backups>
	url: string
}): ReactNode {
	const live = site.data?.deploys.find((deploy) => deploy.live)

	return (
		<>
			<section className="card">
				<div className="card-header">
					<h2>Site</h2>
					<Link to={`/projects/${project.ref}/site`}>All deploys</Link>
				</div>
				{site.isError && <p className="muted">The site could not be read.</p>}
				{site.data !== undefined && (
					<>
						<p className="site-address">
							{!serving(site.data) ? (
								<span className="muted">No site yet</span>
							) : (
								<a href={site.data.url} target="_blank" rel="noreferrer">
									{site.data.url}
								</a>
							)}
						</p>
						{!serving(site.data) && (
							<p className="muted">
								Deploy a built folder with <span className="mono">sibilla deploy ./dist</span>.
							</p>
						)}
						{live !== undefined && (
							<dl className="facts">
								<dt>Live deploy</dt>
								<dd>{live.number}</dd>
								<dt>Deployed</dt>
								<dd>
									{`${relativeTime(live.created_at, new Date())} by ${live.created_by ?? 'unknown'}`}
								</dd>
								{live.kind === 'image' ? (
									<>
										<dt>Image</dt>
										<dd className="mono deploy-image">{contentOf(live)}</dd>
									</>
								) : (
									<>
										<dt>Size</dt>
										<dd>{contentOf(live)}</dd>
									</>
								)}
							</dl>
						)}
					</>
				)}
			</section>

			{siteOnly(project.status) || backendGoing(project.status) ? (
				<BackendCard project={project} />
			) : (
				<BackendFacts project={project} keys={keys} backups={backups} url={url} />
			)}
		</>
	)
}

function BackendFacts({
	project,
	keys,
	backups,
	url,
}: {
	project: Project
	keys: UseQueryResult<Awaited<ReturnType<typeof projectKeys>>>
	backups: UseQueryResult<Backups>
	url: string
}): ReactNode {
	const key = keys.data === undefined ? null : publishableKey(keys.data)

	return (
		<>
			<section className="card">
				<div className="card-header">
					<h2>Connect your app</h2>
				</div>
				<div className="connect-fields">
					<div className="connect-field">
						<label htmlFor="project-url">Project URL</label>
						<div className="input-with-copy">
							<input id="project-url" readOnly value={url} />
							<CopyButton value={url} label="Copy" />
						</div>
					</div>
					<div className="connect-field">
						<label htmlFor="publishable-key">Publishable key</label>
						{key !== null ? (
							<div className="input-with-copy">
								<input id="publishable-key" readOnly value={key} />
								<CopyButton value={key} label="Copy" />
							</div>
						) : (
							<input
								id="publishable-key"
								readOnly
								value={
									keys.isError
										? keys.error instanceof ApiError
											? keys.error.message
											: 'the key could not be read'
										: 'The key is there once the project is healthy.'
								}
								className="muted"
							/>
						)}
					</div>
				</div>
				<div className="command-row">
					{commands(project.ref).map((command) => (
						<div className="code-block" key={command}>
							<span>{command}</span>
							<CopyButton value={command} label="Copy" />
						</div>
					))}
				</div>
			</section>

			<section className="card" aria-label="Backups">
				<div className="card-header">
					<h2>Backups</h2>
				</div>
				{!healthy(project.status) && <p className="muted">Backups show up once the project is healthy.</p>}
				{healthy(project.status) && backups.isError && <p className="muted">The backups could not be read.</p>}
				{healthy(project.status) && backups.data !== undefined && <BackupFacts summary={backupSummary(backups.data, new Date())} />}
			</section>
		</>
	)
}

function BackupFacts({ summary }: { summary: ReturnType<typeof backupSummary> }): ReactNode {
	return (
		<>
			<Notice kind={summary.kind}>{summary.headline}</Notice>
			{summary.problems.length > 0 && (
				<ul>
					{summary.problems.map((problem) => (
						<li key={problem}>{problem}</li>
					))}
				</ul>
			)}
			{summary.facts.length > 0 && (
				<dl className="facts">
					{summary.facts.map(([term, value]) => (
						<Fragment key={term}>
							<dt>{term}</dt>
							<dd>{value}</dd>
						</Fragment>
					))}
				</dl>
			)}
		</>
	)
}
