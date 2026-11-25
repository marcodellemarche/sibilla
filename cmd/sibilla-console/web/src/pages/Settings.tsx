// A project's settings: the name and the ref, the sign-in addresses, the keys,
// the function secrets and the delete.

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useBlocker, useNavigate, useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
	ApiError,
	authConfig,
	deleteProject,
	deleteSecret,
	patchAuthConfig,
	projectKeys,
	publishableKey,
	secretKey,
	secrets as readSecrets,
	setSecret,
	type Secret,
} from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import { gone, useProject } from '../queries.ts'
import { isARef } from '../ref.ts'
import {
	applying,
	changedFields,
	fieldsOf,
	hasChanges,
	type AuthFields,
} from '../settings.ts'
import { healthy } from '../status.ts'
import { useTitle } from '../useTitle.ts'
import { Shell } from '../components/Shell.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { CopyButton, Dialog, Notice, PageHeader, Status } from '../components/ui.tsx'

// The state of the navigation away from a deleted project, which has nothing left to save.
const projectDeleted = 'project deleted'

export function SettingsPage(): ReactNode {
	const { ref = '' } = useParams()
	if (!isARef(ref)) return <UnknownProjectPage />
	// Keyed by the ref: what is typed and revealed for one project is never on another's page.
	return <Settings key={ref} ref={ref} />
}

function Settings({ ref }: { ref: string }): ReactNode {
	const shown = useProject(ref)
	useTitle(shown.data === undefined ? 'Settings' : `${shown.data.name} settings`)

	if (shown.isPending) {
		return (
			<Shell ref={ref}>
				<div className="page-column">
					<PageHeader title="Settings" />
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
					<PageHeader title="Something did not work" />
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
	const usable = healthy(project.status)

	return (
		<Shell ref={ref}>
			<div className="page-column">
				<PageHeader title={`${project.name} settings`} />
				{/* A poll that fails keeps the page it has: the facts are the last
				    ones read, and the person is told the refresh did not happen. */}
				{shown.error !== null && (
					<Notice kind="warning">
						The refresh did not happen: {shown.error instanceof ApiError ? shown.error.message : 'the console is not reachable'}.{' '}
						<button type="button" className="button button-plain" onClick={() => void shown.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				<General name={project.name} ref={project.ref} />
				{usable ? (
					<>
						<SignInAddresses ref={project.ref} />
						<APIKeys ref={project.ref} />
						<FunctionSecrets ref={project.ref} />
					</>
				) : (
					<section className="card">
						<p className="muted">
							The sign-in addresses, the keys and the secrets are here once the project is healthy: it is{' '}
							<Status status={project.status} />.
						</p>
					</section>
				)}
				<DeleteProject name={project.name} ref={project.ref} />
			</div>
		</Shell>
	)
}

function General({ name, ref }: { name: string; ref: string }): ReactNode {
	return (
		<section className="card">
			<h2>General</h2>
			<div className="field">
				<label htmlFor="project-name">Name</label>
				<input id="project-name" readOnly value={name} />
			</div>
			<div className="field">
				<label htmlFor="project-ref">Ref</label>
				<div className="input-with-copy">
					<input id="project-ref" readOnly className="mono" value={ref} />
					<CopyButton value={ref} label="Copy" />
				</div>
			</div>
			<p className="muted">The ref names the project in every address and command, and it never changes.</p>
		</section>
	)
}

function SignInAddresses({ ref }: { ref: string }): ReactNode {
	const client = useQueryClient()
	const config = useQuery({ queryKey: ['auth-config', ref], queryFn: () => authConfig(ref), retry: false })
	const [typed, setTyped] = useState<Partial<AuthFields>>({})
	const [error, setError] = useState<string | null>(null)
	const [saved, setSaved] = useState(false)
	const [busy, setBusy] = useState(false)

	// The fields a person sees are what the API answered, until they type.
	const savedFields = config.data === undefined ? null : fieldsOf(config.data)
	const fields = savedFields === null ? null : { ...savedFields, ...typed }
	const dirty = config.data !== undefined && fields !== null && hasChanges(config.data, fields)

	// Leaving with a change that was never saved asks first: the router owns the
	// pages, and the browser owns a reload or a closed tab.
	const blocker = useBlocker(
		({ currentLocation, nextLocation }) =>
			dirty && currentLocation.pathname !== nextLocation.pathname && nextLocation.state !== projectDeleted,
	)
	useEffect(() => {
		if (!dirty) return
		const warn = (event: BeforeUnloadEvent): void => event.preventDefault()
		window.addEventListener('beforeunload', warn)
		return () => window.removeEventListener('beforeunload', warn)
	}, [dirty])

	function edit(change: Partial<AuthFields>): void {
		setTyped((now) => ({ ...now, ...change }))
		setSaved(false)
	}

	async function save(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (config.data === undefined || fields === null || busy) return
		const body = changedFields(config.data, fields)
		if (Object.keys(body).length === 0) return
		setBusy(true)
		setError(null)
		setSaved(false)
		try {
			const answer = await patchAuthConfig(ref, body)
			client.setQueryData(['auth-config', ref], answer)
			// What was typed while the save was on its way is not saved yet.
			setTyped((now) => (now === typed ? {} : now))
			setSaved(true)
		} catch (failure) {
			// The refusal is the API's own, and what was typed stays where it is.
			setError(failure instanceof ApiError ? failure.message : 'the sign-in addresses were not saved')
		} finally {
			setBusy(false)
		}
	}

	return (
		<section className="card">
			<h2>Sign-in addresses</h2>
			{config.isError && (
				<Notice kind="danger">
					{config.error instanceof ApiError ? config.error.message : 'the sign-in addresses could not be read'}{' '}
					<button type="button" className="button button-plain" onClick={() => void config.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			{fields !== null && config.data !== undefined && (
				<form onSubmit={(event) => void save(event)}>
					{error !== null && <Notice kind="danger">{error}</Notice>}
					{saved && <Notice kind="success">{applying}</Notice>}
					<div className="field">
						<label htmlFor="site-url">Site URL</label>
						<input
							id="site-url"
							name="site_url"
							type="text"
							autoComplete="off"
							value={fields.siteURL}
							onChange={(event) => edit({ siteURL: event.target.value })}
						/>
					</div>
					<div className="field">
						<label htmlFor="uri-allow-list">Allowed redirect addresses, one per line</label>
						<textarea
							id="uri-allow-list"
							name="uri_allow_list"
							rows={4}
							value={fields.allowList}
							onChange={(event) => edit({ allowList: event.target.value })}
						/>
					</div>
					<button type="submit" className="button button-primary" disabled={!dirty || busy}>
						{busy ? 'Saving' : 'Save sign-in addresses'}
					</button>
				</form>
			)}
			{blocker.state === 'blocked' && (
				<Dialog title="Leave without saving?" onClose={() => blocker.reset?.()}>
					<p>The sign-in addresses you changed were not saved. Leaving loses them.</p>
					<div className="dialog-actions">
						<button type="button" className="button button-secondary" onClick={() => blocker.reset?.()}>
							Stay
						</button>
						<button type="button" className="button button-danger" onClick={() => blocker.proceed?.()}>
							Leave
						</button>
					</div>
				</Dialog>
			)}
		</section>
	)
}

function APIKeys({ ref }: { ref: string }): ReactNode {
	const keys = useQuery({ queryKey: ['keys', ref], queryFn: () => projectKeys(ref), retry: false })
	const key = keys.data === undefined ? null : publishableKey(keys.data)

	return (
		<section className="card">
			<h2>API keys</h2>
			{keys.isError && (
				<Notice kind="danger">
					{keys.error instanceof ApiError ? keys.error.message : 'the keys could not be read'}{' '}
					<button type="button" className="button button-plain" onClick={() => void keys.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			<div className="key-row">
				<div className="key-text">
					<h3>Publishable</h3>
					<p className="mono muted">{key ?? 'The key is there once the project is healthy.'}</p>
				</div>
				{key !== null && <CopyButton value={key} label="Copy" />}
			</div>
			<SecretKey ref={ref} />
		</section>
	)
}

// SecretKey is the one place a project's secret key is shown. The key lives in
// this component's state and nowhere else: not in the query cache, not in
// storage, and it is gone when the page is left or Hide is pressed.
function SecretKey({ ref }: { ref: string }): ReactNode {
	const [key, setKey] = useState<string | null>(null)
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)
	// A page left while the answer is on its way never sets state on a gone one.
	const live = useRef(true)
	useEffect(() => {
		live.current = true
		return () => {
			live.current = false
		}
	}, [])

	async function reveal(): Promise<void> {
		setBusy(true)
		setError(null)
		try {
			const found = await secretKey(ref)
			if (live.current) setKey(found)
		} catch (failure) {
			if (live.current) setError(failure instanceof ApiError ? failure.message : 'the secret key could not be read')
		} finally {
			if (live.current) setBusy(false)
		}
	}

	return (
		<div className="key-row">
			<div className="key-text">
				<h3>Secret</h3>
				<p className="mono muted">{key ?? '••••••••••••••••'}</p>
				<p className="muted key-note">
					It passes row-level security, so it belongs on a server and never in an app a browser loads.
				</p>
				{error !== null && <Notice kind="danger">{error}</Notice>}
			</div>
			{key === null ? (
				<button type="button" className="button button-secondary" disabled={busy} onClick={() => void reveal()}>
					{busy ? 'Reading' : 'Reveal'}
				</button>
			) : (
				<div className="key-actions">
					<CopyButton value={key} label="Copy" />
					<button type="button" className="button button-secondary" onClick={() => setKey(null)}>
						Hide
					</button>
				</div>
			)}
		</div>
	)
}

function FunctionSecrets({ ref }: { ref: string }): ReactNode {
	const listed = useQuery({ queryKey: ['secrets', ref], queryFn: () => readSecrets(ref), retry: false })
	const [adding, setAdding] = useState(false)
	const [removing, setRemoving] = useState<Secret | null>(null)
	const [written, setWritten] = useState<string | null>(null)

	return (
		<section className="card">
			<div className="card-header">
				<h2>Function secrets</h2>
				<button type="button" className="button button-secondary" onClick={() => setAdding(true)}>
					Add secret
				</button>
			</div>
			{written !== null && (
				<Notice kind="success">
					{written} is written. A function picks it up within seconds, on its next request.
				</Notice>
			)}
			{listed.isError && (
				<Notice kind="danger">
					{listed.error instanceof ApiError ? listed.error.message : 'the secrets could not be read'}{' '}
					<button type="button" className="button button-plain" onClick={() => void listed.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			{listed.data !== undefined && listed.data.length === 0 && (
				<p className="muted">This project has no secrets. A function reads them as its environment.</p>
			)}
			{listed.data !== undefined && listed.data.length > 0 && (
				<ul className="secret-list">
					{listed.data.map((secret) => (
						<li key={secret.name}>
							<span className="mono secret-name">{secret.name}</span>
							<span className="muted when" title={secret.updated_at === undefined ? '' : utcTime(secret.updated_at)}>
								{secret.updated_at === undefined ? 'unknown' : `written ${relativeTime(secret.updated_at, new Date())}`}
							</span>
							<button type="button" className="button button-danger" onClick={() => setRemoving(secret)}>
								Remove
							</button>
						</li>
					))}
				</ul>
			)}
			{adding && (
				<AddSecretDialog
					ref={ref}
					names={(listed.data ?? []).map((secret) => secret.name)}
					onClose={() => setAdding(false)}
					onWritten={(name) => {
						setAdding(false)
						setWritten(name)
					}}
				/>
			)}
			{removing !== null && (
				<RemoveSecretDialog
					ref={ref}
					name={removing.name}
					onClose={() => setRemoving(null)}
					onRemoved={() => {
						setRemoving(null)
						setWritten(null)
					}}
				/>
			)}
		</section>
	)
}

function AddSecretDialog({
	ref,
	names,
	onClose,
	onWritten,
}: {
	ref: string
	names: string[]
	onClose: () => void
	onWritten: (name: string) => void
}): ReactNode {
	const client = useQueryClient()
	const [name, setName] = useState('')
	const [value, setValue] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)
	const replaces = names.includes(name.trim())

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy || name.trim() === '') return
		setBusy(true)
		setError(null)
		try {
			await setSecret(ref, name.trim(), value)
			await client.invalidateQueries({ queryKey: ['secrets', ref] })
			onWritten(name.trim())
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the secret was not written')
			setBusy(false)
		}
	}

	return (
		<Dialog title="Add a secret" onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="secret-name">Name</label>
					<input
						id="secret-name"
						name="name"
						type="text"
						required
						autoComplete="off"
						value={name}
						onChange={(event) => setName(event.target.value)}
					/>
				</div>
				{replaces && (
					<Notice kind="info">
						A secret called {name.trim()} is already there: this replaces its value.
					</Notice>
				)}
				<div className="field">
					<label htmlFor="secret-value">Value</label>
					<textarea
						id="secret-value"
						name="value"
						rows={3}
						value={value}
						onChange={(event) => setValue(event.target.value)}
					/>
				</div>
				<p className="muted">The value is never shown again.</p>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || name.trim() === ''}>
						{busy ? 'Saving' : replaces ? 'Replace secret' : 'Add secret'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}

function RemoveSecretDialog({
	ref,
	name,
	onClose,
	onRemoved,
}: {
	ref: string
	name: string
	onClose: () => void
	onRemoved: () => void
}): ReactNode {
	const client = useQueryClient()
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function remove(): Promise<void> {
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			await deleteSecret(ref, name)
			await client.invalidateQueries({ queryKey: ['secrets', ref] })
			onRemoved()
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the secret was not removed')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Remove ${name}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<p>
				A function reading <span className="mono">{name}</span> gets nothing from it once this is done, and the
				value cannot be read back.
			</p>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={onClose}>
					Keep it
				</button>
				<button type="button" className="button button-danger" disabled={busy} onClick={() => void remove()}>
					{busy ? 'Removing' : `Remove ${name}`}
				</button>
			</div>
		</Dialog>
	)
}

function DeleteProject({ name, ref }: { name: string; ref: string }): ReactNode {
	const [deleting, setDeleting] = useState(false)
	return (
		<section className="card card-danger">
			<div className="key-row">
				<div className="key-text">
					<h2>Delete {name}</h2>
					<p className="muted">The database, the files, the functions and the site go with it.</p>
				</div>
				<button type="button" className="button button-danger" onClick={() => setDeleting(true)}>
					Delete {name}
				</button>
			</div>
			{deleting && <DeleteDialog project={name} ref={ref} onClose={() => setDeleting(false)} />}
		</section>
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
			navigate('/projects', { state: projectDeleted })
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
					The project <span className="mono">{ref}</span> and everything in it is removed: the database, the
					files, the functions and the site. This cannot be undone.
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
