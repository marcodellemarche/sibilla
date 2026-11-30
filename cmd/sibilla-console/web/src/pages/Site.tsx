// A project's Site page: the address, the deploy that is live, the deploys with
// the button that moves to one, the command that deploys a folder, the app
// when the site runs an image, and the custom domains.

import { useState, type ReactNode } from 'react'
import { useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, projectSite, rollbackSite, type Deploy, type Site } from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import {
	appShown,
	contentOf,
	deployRows,
	deployState,
	reasonLines,
	rollbackOutcome,
	serving,
	shortDigest,
	siteInterval,
	truncated,
	unconfirmedRollback,
	type RollbackOutcome,
} from '../site.ts'
import { isARef } from '../ref.ts'
import { siteOpen } from '../status.ts'
import { useProject } from '../queries.ts'
import { useTitle } from '../useTitle.ts'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { SiteApp } from './SiteApp.tsx'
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
		enabled: siteOpen(status),
		// A deploy made from a terminal shows up without a reload: the list is
		// read again while the tab is visible, and when it becomes so.
		refetchInterval: (query) => siteInterval(query.state.data),
		refetchOnWindowFocus: 'always',
		retry: false,
	})
	useTitle(shown.data === undefined ? 'Site' : `Site of ${shown.data.name}`)

	const live = site.data !== undefined && serving(site.data) ? site.data.url : null

	return (
		<ProjectPage
			ref={ref}
			shown={shown}
			page="Site"
			actions={
				live === null ? undefined : (
					<a className="button button-primary" href={live} target="_blank" rel="noreferrer">
						Visit site
					</a>
				)
			}
		>
			{() =>
				site.isError && site.data === undefined ? (
					// A read that fails with nothing to show is the page's failure; one that
					// fails after the list arrived keeps the list and only says so.
					<Notice kind="danger">
						{site.error instanceof ApiError ? site.error.message : 'the site could not be read'}{' '}
						<button type="button" className="button button-plain" onClick={() => void site.refetch()}>
							Try again
						</button>
					</Notice>
				) : site.data === undefined ? null : (
					<SiteBody ref={ref} site={site.data} failure={site.isError ? site.error : null} onRetry={() => void site.refetch()} />
				)
			}
		</ProjectPage>
	)
}

// SiteFacts is the site's address, a link only while something is live, and the live deploy.
function SiteFacts({ site }: { site: Site }): ReactNode {
	return (
		<section className="site-facts">
			<p className="site-address">
				{!serving(site) ? (
					<span className="muted">{site.url}</span>
				) : (
					<a href={site.url} target="_blank" rel="noreferrer">
						{site.url}
					</a>
				)}
			</p>
			<LiveLine site={site} />
		</section>
	)
}

// LiveLine says which deploy is serving, with the facts of it, and which image
// is on its way.
function LiveLine({ site }: { site: Site }): ReactNode {
	const live = site.deploys.find((deploy) => deploy.live)
	const pending = site.deploys.find((deploy) => deploy.number === site.pending)
	return (
		<>
			{live === undefined ? (
				<p className="muted">
					{site.live === null
						? 'nothing is live'
						: `deploy ${site.live} is live, and it is not among the newest ${site.deploys.length} listed below`}
				</p>
			) : (
				<p className="muted">
					<Status status="LIVE" /> deploy {live.number}, deployed <When at={live.created_at} /> by{' '}
					{live.created_by ?? 'unknown'}, <Content deploy={live} />
				</p>
			)}
			{pending !== undefined && (
				<p className="muted">
					<Status status="pending" /> deploy {pending.number}, <Content deploy={pending} />
				</p>
			)}
		</>
	)
}

function When({ at }: { at: string }): ReactNode {
	return (
		<time dateTime={at} title={utcTime(at)}>
			{relativeTime(at, new Date())}
			<span className="visually-hidden"> ({utcTime(at)})</span>
		</time>
	)
}

// Content is what a deploy holds: its files, or its image with the short digest it runs.
function Content({ deploy }: { deploy: Deploy }): ReactNode {
	if (deploy.kind !== 'image') return contentOf(deploy)
	const digest = shortDigest(deploy.digest)
	return (
		<>
			<span className="mono deploy-image">{contentOf(deploy)}</span>
			{digest !== null && (
				<>
					{' '}
					<span className="mono deploy-digest" title={deploy.digest ?? ''}>
						{digest}
					</span>
				</>
			)}
		</>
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
			<SiteFacts site={site} />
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
								{rows.map((row) => (
									<tbody key={row.deploy.number}>
										<tr>
											<td className="mono">{row.deploy.number}</td>
											<td>
												<DeployState deploy={row.deploy} />
											</td>
											<td className={row.deploy.kind === 'image' ? 'deploy-content' : 'when'}>
												<Content deploy={row.deploy} />
												<div className="muted">{row.deploy.created_by ?? 'unknown'}</div>
											</td>
											<td className="when">
												<When at={row.deploy.created_at} />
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
										{row.deploy.state === 'failed' && row.deploy.reason !== '' && <ReasonRow reason={row.deploy.reason} />}
									</tbody>
								))}
							</table>
						</div>
						{truncated(site.deploys) && <p className="muted">Only the latest {site.deploys.length} deploys are listed.</p>}
					</>
				)}
			</section>

			{appShown(site) && <SiteApp ref={ref} />}

			<SiteDomains ref={ref} />
		</>
	)
}

function DeployState({ deploy }: { deploy: Deploy }): ReactNode {
	const state = deployState(deploy)
	if (state === 'kept') return <span className="muted">kept</span>
	return <Status status={state} />
}

// ReasonRow is why an image deploy failed, under its own row, with the app's
// last lines when it crashed.
function ReasonRow({ reason }: { reason: string }): ReactNode {
	const { summary, lines } = reasonLines(reason)
	return (
		<tr className="deploy-reason">
			<td />
			<td colSpan={4}>
				<p>{summary}</p>
				{lines !== null && <pre>{lines}</pre>}
			</td>
		</tr>
	)
}

/** RollbackNotice says what one rollback came to. */
function RollbackNotice({ outcome }: { outcome: RollbackOutcome }): ReactNode {
	switch (outcome.kind) {
		case 'confirmed':
			return outcome.pending ? (
				<Notice kind="info">{`deploy ${outcome.number} is pending: it goes live once the app is ready`}</Notice>
			) : (
				<Notice kind="success">{`deploy ${outcome.number} is live`}</Notice>
			)
		case 'refused':
			return <Notice kind="danger">{outcome.message}</Notice>
		case 'unconfirmed':
			return <Notice kind="warning">{unconfirmedRollback}</Notice>
		case 'signed-out':
			return <Notice kind="danger">The session ended: sign in again.</Notice>
	}
}
