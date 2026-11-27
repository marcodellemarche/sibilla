// A project's Site page: the address, the deploy that is live, the deploys with
// the button that moves to one, the command that deploys a folder, and the
// custom domains.

import { useState, type ReactNode } from 'react'
import { useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, projectSite, rollbackSite, type Site } from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import { contentOf, deployRows, rollbackOutcome, serving, truncated, unconfirmedRollback, type RollbackOutcome } from '../site.ts'
import { isARef } from '../ref.ts'
import { healthy } from '../status.ts'
import { gone, useProject } from '../queries.ts'
import { useTitle } from '../useTitle.ts'
import { Shell } from '../components/Shell.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { SiteDomains } from './SiteDomains.tsx'
import { CopyButton, Notice, Status } from '../components/ui.tsx'

export function SitePage(): ReactNode {
	const { ref = '' } = useParams()
	if (!isARef(ref)) return <UnknownProjectPage />
	return <SiteView key={ref} ref={ref} />
}

function SiteView({ ref }: { ref: string }): ReactNode {
	const shown = useProject(ref)
	const status = shown.data?.status ?? ''
	const site = useQuery({
		queryKey: ['site', ref],
		queryFn: () => projectSite(ref),
		enabled: healthy(status),
		// A deploy made from a terminal shows up without a reload: the list is
		// read again every 30 s while the tab is visible, and when it becomes so.
		refetchInterval: 30000,
		refetchOnWindowFocus: 'always',
		retry: false,
	})
	useTitle(shown.data === undefined ? 'Site' : `Site of ${shown.data.name}`)

	if (shown.isPending) {
		return (
			<Shell ref={ref}>
				<div className="page-column">
					<header className="page-header">
						<div className="page-header-text">
							<h1>Site</h1>
						</div>
					</header>
					<p className="muted">Reading the project…</p>
				</div>
			</Shell>
		)
	}
	if (gone(shown.error)) return <UnknownProjectPage />
	if (shown.data === undefined) {
		return (
			<Shell ref={ref}>
				<div className="page-column">
					<header className="page-header">
						<div className="page-header-text">
							<h1>Site</h1>
						</div>
					</header>
					<Notice kind="danger">
						{shown.error instanceof ApiError ? shown.error.message : 'the project could not be read'}
					</Notice>
					<button type="button" className="button button-secondary" onClick={() => void shown.refetch()}>
						Try again
					</button>
				</div>
			</Shell>
		)
	}

	const project = shown.data
	return (
		<Shell ref={ref}>
			<div className="page-column">
				<SiteHeader name={project.name} site={healthy(project.status) ? site.data : undefined} />
				{!healthy(project.status) && (
					<>
						<Status status={project.status} />
						<Notice kind="info">A site shows up once the project is healthy, so there is nothing to deploy to yet.</Notice>
					</>
				)}
				{/* A read that fails with nothing to show is the page's failure; one that
				    fails after the list arrived keeps the list and only says so. */}
				{healthy(project.status) && site.isError && site.data === undefined && (
					<Notice kind="danger">
						{site.error instanceof ApiError ? site.error.message : 'the site could not be read'}{' '}
						<button type="button" className="button button-plain" onClick={() => void site.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				{healthy(project.status) && site.data !== undefined && (
					<SiteBody ref={ref} site={site.data} failure={site.isError ? site.error : null} onRetry={() => void site.refetch()} />
				)}
			</div>
		</Shell>
	)
}

// SiteHeader is the page's title, the address, and the way to the site: a link
// only while something is live, since nothing else is there to open.
function SiteHeader({ name, site }: { name: string; site: Site | undefined }): ReactNode {
	return (
		<header className="page-header">
			<div className="page-header-text">
				<h1>{name}</h1>
				{site !== undefined && (
					<p className="site-address">
						{!serving(site) ? (
							<span className="muted">{site.url}</span>
						) : (
							<a href={site.url} target="_blank" rel="noreferrer">
								{site.url}
							</a>
						)}
					</p>
				)}
				{site !== undefined && <LiveLine site={site} />}
			</div>
			{site !== undefined && serving(site) && (
				<a className="button button-primary" href={site.url} target="_blank" rel="noreferrer">
					Visit site
				</a>
			)}
		</header>
	)
}

// LiveLine says which deploy is serving, with the facts of it.
function LiveLine({ site }: { site: Site }): ReactNode {
	const live = site.deploys.find((deploy) => deploy.live)
	if (live === undefined) {
		return (
			<p className="muted">
				{site.live === null
					? 'nothing is live'
					: `deploy ${site.live} is live, and it is not among the newest ${site.deploys.length} listed below`}
			</p>
		)
	}
	return (
		<p className="muted">
			<Status status="LIVE" /> deploy {live.number}, deployed{' '}
			<time dateTime={live.created_at} title={utcTime(live.created_at)}>
				{relativeTime(live.created_at, new Date())}
				<span className="visually-hidden"> ({utcTime(live.created_at)})</span>
			</time>{' '}
			by {live.created_by ?? 'unknown'}, {contentOf(live)}
		</p>
	)
}

function SiteBody({
	ref,
	site,
	failure,
	onRetry,
}: {
	ref: string
	site: Site
	failure: unknown
	onRetry: () => void
}): ReactNode {
	const client = useQueryClient()
	const [outcome, setOutcome] = useState<RollbackOutcome | null>(null)
	const [asking, setAsking] = useState(false)
	const rows = deployRows(site.deploys, site.live)

	// One rollback at a time: every button is off while one is being asked, and
	// the answer is never sent twice.
	async function roll(number: number): Promise<void> {
		if (asking) return
		setAsking(true)
		setOutcome(null)
		let answer: { deploy: Awaited<ReturnType<typeof rollbackSite>> } | { error: unknown }
		try {
			answer = { deploy: await rollbackSite(ref, number) }
		} catch (failure) {
			answer = { error: failure }
		}
		setOutcome(rollbackOutcome(number, answer))
		// Whatever happened, the list is the only thing that says which deploy is
		// live now, so it is read again.
		await client.invalidateQueries({ queryKey: ['site', ref] })
		setAsking(false)
	}

	return (
		<>
			{outcome !== null && <RollbackNotice outcome={outcome} />}
			{failure !== null && (
				<Notice kind="warning">
					The list may be out of date, the last read did not happen:{' '}
					{failure instanceof ApiError ? failure.message : 'the console is not reachable'}.{' '}
					<button type="button" className="button button-plain" onClick={onRetry}>
						Try again
					</button>
				</Notice>
			)}

			<section className="terminal-card">
				<h2>Deploy a built folder</h2>
				<code>{`sibilla deploy ./dist --project ${ref}`}</code>
				<CopyButton value={`sibilla deploy ./dist --project ${ref}`} label="Copy" />
			</section>

			<section className="stack">
				<h2>Deploys</h2>
				{rows.length === 0 ? (
					<div className="empty">
						<p>Nothing is deployed yet.</p>
						<p className="muted">The first deploy shows up here, and the site answers at its address.</p>
					</div>
				) : (
					<>
						<div className="table-scroll">
							<table>
								<thead>
									<tr>
										<th scope="col">Deploy</th>
										<th scope="col">State</th>
										<th scope="col">Content</th>
										<th scope="col">Deployed</th>
										<th scope="col">Action</th>
									</tr>
								</thead>
								<tbody>
									{rows.map((row) => (
										<tr key={row.deploy.number}>
											<td className="mono">{row.deploy.number}</td>
											<td>{row.deploy.live ? <Status status="LIVE" /> : <span className="muted">kept</span>}</td>
											<td className="when">
												{contentOf(row.deploy)}
												<div className="muted">{row.deploy.created_by ?? 'unknown'}</div>
											</td>
											<td className="when">
												<time dateTime={row.deploy.created_at} title={utcTime(row.deploy.created_at)}>
													{relativeTime(row.deploy.created_at, new Date())}
													<span className="visually-hidden"> ({utcTime(row.deploy.created_at)})</span>
												</time>
											</td>
											<td>
												{row.label !== null && (
													<button
														type="button"
														className="button button-secondary"
														disabled={asking}
														onClick={() => void roll(row.deploy.number)}
													>
														{row.label}
													</button>
												)}
											</td>
										</tr>
									))}
								</tbody>
							</table>
						</div>
						{truncated(site.deploys) && <p className="muted">Only the latest {site.deploys.length} deploys are listed.</p>}
					</>
				)}
			</section>

			<SiteDomains ref={ref} />
		</>
	)
}

/** RollbackNotice says what one rollback came to. */
function RollbackNotice({ outcome }: { outcome: RollbackOutcome }): ReactNode {
	switch (outcome.kind) {
		case 'confirmed':
			return <Notice kind="success">{`deploy ${outcome.number} is live`}</Notice>
		case 'refused':
			return <Notice kind="danger">{outcome.message}</Notice>
		case 'unconfirmed':
			return <Notice kind="warning">{unconfirmedRollback}</Notice>
		case 'signed-out':
			return <Notice kind="danger">The session ended: sign in again.</Notice>
	}
}
