// A project's backend as something it has or not: the card that adds one or
// removes it, and the two dialogs that ask first.

import { useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { addBackend, ApiError, projectBackups, removeBackend, type Project } from '../api.ts'
import { forgetBackend } from '../queries.ts'
import { backendAway, removable, siteOnly } from '../status.ts'
import { Dialog, Notice, Status } from './ui.tsx'

/** BackendCard is Add backend without one, Remove backend with one, and the status while it moves. */
export function BackendCard({ project, remove = false }: { project: Project; remove?: boolean }): ReactNode {
	const [asking, setAsking] = useState<'add' | 'remove' | null>(null)
	const removing = remove && removable(project.status)
	const action = siteOnly(project.status) ? (
		<button type="button" className="button button-primary" onClick={() => setAsking('add')}>
			Add backend
		</button>
	) : removing ? (
		<button type="button" className="button button-danger" onClick={() => setAsking('remove')}>
			Remove backend
		</button>
	) : null

	return (
		<section className={removing ? 'card card-danger' : 'card'} aria-label="Backend">
			<div className="key-row">
				<div className="key-text">
					<h2>Backend</h2>
					<Status status={project.status} />
				</div>
				{action}
			</div>
			{asking === 'add' && <AddBackendDialog project={project} onClose={() => setAsking(null)} />}
			{asking === 'remove' && <RemoveBackendDialog project={project} onClose={() => setAsking(null)} />}
		</section>
	)
}

// moved puts the project's new status in place at once, so the page and the
// menu move without waiting for the next poll, and reads the list again.
async function moved(client: ReturnType<typeof useQueryClient>, ref: string, answer: Project | undefined, status: string): Promise<void> {
	client.setQueryData<Project>(['project', ref], (was) => was && { ...was, status: answer?.status ?? status })
	await client.invalidateQueries({ queryKey: ['projects'] })
}

function AddBackendDialog({ project, onClose }: { project: Project; onClose: () => void }): ReactNode {
	const client = useQueryClient()
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function add(): Promise<void> {
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			const answer = await addBackend(project.ref)
			forgetBackend(client, project.ref)
			await moved(client, project.ref, answer, 'COMING_UP')
			onClose()
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the backend was not added')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Add a backend to ${project.name}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<dl className="facts facts-words">
				<dt>Comes</dt>
				<dd>a database, sign-in, storage, functions, realtime, new keys</dd>
				<dt>Stays</dt>
				<dd>the site, its domains, its address</dd>
			</dl>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={onClose}>
					Cancel
				</button>
				<button type="button" className="button button-primary" disabled={busy} onClick={() => void add()}>
					{busy ? 'Adding' : 'Add backend'}
				</button>
			</div>
		</Dialog>
	)
}

function RemoveBackendDialog({ project, onClose }: { project: Project; onClose: () => void }): ReactNode {
	const client = useQueryClient()
	// Whether the install keeps backups decides where the final copy goes, or
	// that there is none: the backups route says it for every project with a backend.
	const backups = useQuery({
		queryKey: ['backups', project.ref],
		queryFn: () => projectBackups(project.ref),
		enabled: !backendAway(project.status),
		retry: false,
	})
	const [typed, setTyped] = useState('')
	const [withoutCopy, setWithoutCopy] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)
	const copied = backups.data?.enabled
	const ready = copied === true || (copied === false && withoutCopy)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy || !ready || typed !== project.name) return
		setBusy(true)
		setError(null)
		try {
			const answer = await removeBackend(project.ref, project.name, copied === false)
			// The status first: a backend query still on the page would read the
			// backend that is going, and get the API's 409.
			await moved(client, project.ref, answer, 'PAUSING')
			forgetBackend(client, project.ref)
			onClose()
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the backend was not removed')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Remove the backend of ${project.name}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			{backups.isError && (
				<Notice kind="danger">
					{backups.error instanceof ApiError ? backups.error.message : 'the backups could not be read'}{' '}
					<button type="button" className="button button-plain" onClick={() => void backups.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			<form onSubmit={(event) => void submit(event)}>
				<dl className="facts facts-words">
					<dt>Goes</dt>
					<dd>the database, the users, the files, the functions and their secrets, the keys</dd>
					<dt>Stays</dt>
					<dd>the site, its domains, its address</dd>
					<dt>Final copy</dt>
					<dd>{copied === undefined ? <span className="skeleton skeleton-status" aria-hidden="true" /> : copied ? 'the backup bucket' : 'none'}</dd>
				</dl>
				{copied === false && (
					<>
						<Notice kind="danger">This platform has no backups: the data is lost.</Notice>
						<label className="field-check" htmlFor="without-copy">
							<input
								id="without-copy"
								name="without_copy"
								type="checkbox"
								checked={withoutCopy}
								onChange={(event) => setWithoutCopy(event.target.checked)}
							/>
							<span>Remove without a copy</span>
						</label>
					</>
				)}
				<div className="field">
					<label htmlFor="confirm-backend-name">Type {project.name} to confirm</label>
					<input
						id="confirm-backend-name"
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
					<button type="submit" className="button button-danger" disabled={busy || !ready || typed !== project.name}>
						{busy ? 'Removing' : `Remove the backend of ${project.name}`}
					</button>
				</div>
			</form>
		</Dialog>
	)
}
