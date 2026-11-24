// A project's overview: its status, its site, the key an app is configured with,
// the commands that carry it, and the way to delete it.

import { useState, type FormEvent, type ReactNode } from 'react'
import { useNavigate, useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, deleteProject, projectKeys, projectSite, publishableKey } from '../api.ts'
import { formatSize, relativeTime } from '../format.ts'
import { projectURL } from '../platform.ts'
import { commands } from '../platform.ts'
import { healthy } from '../status.ts'
import { useSession } from '../session.tsx'
import { useProject } from '../queries.ts'
import { useTitle } from '../useTitle.ts'
import { Shell } from '../components/Shell.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { CopyButton, Dialog, Notice, PageHeader, Status } from '../components/ui.tsx'

/** isARef says whether a path segment is a project's ref: 20 lower case letters and digits. */
export function isARef(ref: string): boolean {
	return /^[a-z0-9]{20}$/.test(ref)
}

export function OverviewPage(): ReactNode {
	const { ref = '' } = useParams()
	// A segment that is not a ref is not a project's page, and no request is sent
	// for it: the proxy would only refuse the path.
	if (!isARef(ref)) return <UnknownProjectPage />
	return <Overview ref={ref} />
}

function Overview({ ref }: { ref: string }): ReactNode {
	const { session } = useSession()
	const shown = useProject(ref)
	const status = shown.data?.status ?? ''

	const keys = useQuery({ queryKey: ['keys', ref], queryFn: () => projectKeys(ref), enabled: healthy(status), retry: false })
	const site = useQuery({ queryKey: ['site', ref], queryFn: () => projectSite(ref), enabled: healthy(status), retry: false })
	const [deleting, setDeleting] = useState(false)
	useTitle(shown.data?.name ?? 'Project')

	if (shown.isPending) {
		return (
			<Shell ref={ref}>
				<PageHeader title={ref} />
				<p className="muted">Reading the project…</p>
			</Shell>
		)
	}
	// A 404 is a project that is not there, or another organization's: a page of
	// its own, not an error nobody can act on.
	if (shown.data === undefined) {
		if (shown.error instanceof ApiError && shown.error.status === 404) return <UnknownProjectPage />
		return (
			<Shell ref={ref}>
				<PageHeader title="Something did not work" />
				<Notice kind="danger">
					{shown.error instanceof ApiError ? shown.error.message : 'the project could not be read'}
				</Notice>
				<button type="button" className="button button-secondary" onClick={() => void shown.refetch()}>
					Try again
				</button>
			</Shell>
		)
	}

	const project = shown.data
	const key = keys.data === undefined ? null : publishableKey(keys.data)
	const address = session?.platform ?? ''
	const url = projectURL(address, project.ref)
	const live = site.data?.deploys.find((deploy) => deploy.live)

	return (
		<Shell ref={ref}>
			<RidgeHeader
				name={project.name}
				status={project.status}
				ref={project.ref}
				visit={live === undefined ? null : (site.data?.url ?? null)}
			/>

			{/* A poll that fails keeps the page it has: the facts are still the last
			    ones read, and the person is told the refresh did not happen. */}
			{shown.error !== null && (
				<Notice kind="warning">
					The refresh did not happen: {shown.error instanceof ApiError ? shown.error.message : 'the console is not reachable'}.{' '}
					<button type="button" className="button button-plain" onClick={() => void shown.refetch()}>
						Try again
					</button>
				</Notice>
			)}

			<section className="card">
				<div className="card-header">
					<h2>Site</h2>
					<a href={`/projects/${project.ref}/site`}>All deploys</a>
				</div>
				{!healthy(project.status) && <p className="muted">A site shows up once the project is healthy.</p>}
				{healthy(project.status) && site.isError && <p className="muted">The site could not be read.</p>}
				{healthy(project.status) && site.data !== undefined && (
					<>
						<p className="site-address">
							{live === undefined ? (
								<span className="muted">No site yet</span>
							) : (
								<a href={site.data.url} target="_blank" rel="noreferrer">
									{site.data.url}
								</a>
							)}
						</p>
						{live === undefined && (
							<p className="muted">
								Deploy a built folder with <span className="mono">sibilla deploy ./dist</span>.
							</p>
						)}
						<dl className="facts">
							<dt>Live deploy</dt>
							<dd>{live === undefined ? '—' : live.number}</dd>
							<dt>Deployed</dt>
							<dd>
								{live === undefined ? '—' : `${relativeTime(live.created_at, new Date())} by ${live.created_by ?? 'unknown'}`}
							</dd>
							<dt>Size</dt>
							<dd>
								{live === undefined ? '—' : `${live.files} ${live.files === 1 ? 'file' : 'files'}, ${formatSize(live.bytes)}`}
							</dd>
						</dl>
					</>
				)}
			</section>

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

			<section className="card">
				<div className="card-header">
					<h2>Delete this project</h2>
				</div>
				<p className="muted">The project and everything in it is removed. This cannot be undone.</p>
				<button type="button" className="button button-danger" onClick={() => setDeleting(true)}>
					Delete {project.name}
				</button>
			</section>

			{deleting && <DeleteDialog project={project.name} ref={project.ref} onClose={() => setDeleting(false)} />}
		</Shell>
	)
}

// RidgeHeader is the page's header: the name, the status and the ref, the way to
// the site, and the Sibillini ridge behind them. The ridge is decorative, so it
// never carries a word's contrast.
function RidgeHeader({
	name,
	status,
	ref,
	visit,
}: {
	name: string
	status: string
	ref: string
	visit: string | null
}): ReactNode {
	return (
		<header className="ridge-header">
			<svg className="ridge" aria-hidden="true" viewBox="0 0 1040 168" preserveAspectRatio="xMidYMax slice">
				<path className="ridge-back" d="M0 168 L0 120 L120 84 L210 110 L360 42 L470 96 L560 70 L700 128 L820 88 L930 118 L1040 92 L1040 168 Z" />
				<path className="ridge-front" d="M420 168 L560 132 L700 60 L760 30 L838 98 L872 78 L980 136 L1040 120 L1040 168 Z" />
			</svg>
			<div className="ridge-text">
				<h1>{name}</h1>
				<p className="ridge-facts">
					<Status status={status} />
					<span className="mono muted">{ref}</span>
				</p>
			</div>
			{visit !== null && (
				<a className="button button-primary" href={visit} target="_blank" rel="noreferrer">
					Visit site
				</a>
			)}
		</header>
	)
}

function DeleteDialog({ project, ref, onClose }: { project: string; ref: string; onClose: () => void }): ReactNode {
	const navigate = useNavigate()
	const client = useQueryClient()
	const [typed, setTyped] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		setBusy(true)
		setError(null)
		try {
			await deleteProject(ref)
			await client.invalidateQueries({ queryKey: ['projects'] })
			navigate('/projects')
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the project could not be deleted')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Delete ${project}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<p>
					The project <span className="mono">{ref}</span> and everything in it is removed. This cannot be undone.
				</p>
				<div className="field">
					<label htmlFor="confirm-name">Type {project} to confirm</label>
					<input
						id="confirm-name"
						name="name"
						type="text"
						autoComplete="off"
						value={typed}
						onChange={(event) => setTyped(event.target.value)}
					/>
				</div>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Keep it
					</button>
					<button type="submit" className="button button-danger" disabled={busy || typed !== project}>
						{busy ? 'Deleting' : `Delete ${project}`}
					</button>
				</div>
			</form>
		</Dialog>
	)
}
