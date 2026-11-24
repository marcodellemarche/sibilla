// A project's overview: its status, its site, the key an app is configured with,
// the commands that carry it, and the way to delete it.

import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, deleteProject, project as readProject, projectKeys, projectSite, publishableKey } from '../api.ts'
import { relativeTime } from '../format.ts'
import { commands, projectURL } from '../platform.ts'
import { pollInterval } from '../poll.ts'
import { healthy } from '../status.ts'
import { useSession } from '../session.tsx'
import { Shell } from '../components/Shell.tsx'
import { CopyButton, CopyRow, Dialog, Notice, PageHeader, Status } from '../components/ui.tsx'

/** useVisible says whether the tab is showing: a hidden one asks for nothing. */
function useVisible(): boolean {
	const [visible, setVisible] = useState(!document.hidden)
	useEffect(() => {
		const onChange = (): void => setVisible(!document.hidden)
		document.addEventListener('visibilitychange', onChange)
		return () => document.removeEventListener('visibilitychange', onChange)
	}, [])
	return visible
}

export function OverviewPage(): ReactNode {
	const { ref = '' } = useParams()
	const { session } = useSession()
	const visible = useVisible()
	const shown = useQuery({
		queryKey: ['project', ref],
		queryFn: () => readProject(ref),
		refetchInterval: (query) => pollInterval(query.state.data?.status ?? 'COMING_UP', !visible),
	})
	const status = shown.data?.status ?? ''

	const keys = useQuery({ queryKey: ['keys', ref], queryFn: () => projectKeys(ref), enabled: healthy(status), retry: false })
	const site = useQuery({ queryKey: ['site', ref], queryFn: () => projectSite(ref), enabled: healthy(status), retry: false })
	const [deleting, setDeleting] = useState(false)

	if (shown.isPending) {
		return (
			<Shell ref={ref}>
				<PageHeader title={ref} />
				<p className="muted">Reading the project…</p>
			</Shell>
		)
	}
	if (shown.isError) {
		const failure = shown.error
		return (
			<Shell ref={ref}>
				<PageHeader title="Something did not work" />
				<Notice kind="danger">{failure instanceof ApiError ? failure.message : 'the project could not be read'}</Notice>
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
			<PageHeader
				title={project.name}
				actions={
					site.data !== undefined && (
						<a className="button button-secondary" href={site.data.url} target="_blank" rel="noreferrer">
							Visit site
						</a>
					)
				}
			/>
			<p className="muted">
				<Status status={project.status} /> <span className="mono">{project.ref}</span>
			</p>

			<div className="cards">
				<section className="card">
					<div className="card-header">
						<h2>Site</h2>
						<Link to={`/projects/${project.ref}/site`}>All deploys</Link>
					</div>
					{!healthy(project.status) && <p className="muted">A site shows up once the project is healthy.</p>}
					{healthy(project.status) && site.isError && <p className="muted">The site could not be read.</p>}
					{healthy(project.status) && site.data !== undefined && (
						<>
							<p>
								<a href={site.data.url} target="_blank" rel="noreferrer">
									{site.data.url}
								</a>
							</p>
							<dl className="facts">
								<dt>Live deploy</dt>
								<dd>{live === undefined ? 'nothing is live' : live.number}</dd>
								<dt>Deployed</dt>
								<dd>
									{live === undefined ? '—' : `${relativeTime(live.created_at, new Date())} by ${live.created_by ?? 'unknown'}`}
								</dd>
							</dl>
						</>
					)}
				</section>
				<section className="card">
					<div className="card-header">
						<h2>Backend</h2>
						{healthy(project.status) && (
							<a href={`/projects/${project.ref}/studio?section=database`} target="_blank" rel="noreferrer">
								Open database ↗
							</a>
						)}
					</div>
					<dl className="facts">
						<dt>Database</dt>
						<dd>
							<Status status={project.status} />
						</dd>
					</dl>
					{!healthy(project.status) && <p className="muted">The backend opens once the project is healthy.</p>}
				</section>
			</div>

			<section className="card">
				<div className="card-header">
					<h2>Connect your app</h2>
				</div>
				<div className="field">
					<label htmlFor="project-url">Project URL</label>
				</div>
				<CopyRow value={url} label="Copy" />
				<div className="field">
					<label htmlFor="publishable-key">Publishable key</label>
				</div>
				{key !== null ? (
					<CopyRow value={key} label="Copy" />
				) : (
					<p className="muted">
						{keys.isError
							? keys.error instanceof ApiError
								? keys.error.message
								: 'the key could not be read'
							: 'The key is there once the project is healthy.'}
					</p>
				)}
				{commands(address, project.ref).map((command) => (
					<div className="code-block" key={command}>
						<span>{command}</span>
						<CopyButton value={command} label="Copy" />
					</div>
				))}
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
