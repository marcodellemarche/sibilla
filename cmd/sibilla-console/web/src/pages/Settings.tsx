// A project's settings: the name and the ref, the sign-in addresses, the keys,
// the function secrets, whether it is backed up, the backend and the delete.

import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useNavigate, useParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
	ApiError,
	deleteProject,
	deleteSecret,
	projectBackups,
	projectKeys,
	publishableKey,
	secretKey,
	secrets as readSecrets,
	setSecret,
	type Project,
	type Secret,
} from '../api.ts'
import { backupSetting } from '../backups.ts'
import { relativeTime, utcTime } from '../format.ts'
import { useProject } from '../queries.ts'
import { isARef } from '../ref.ts'
import { applying, changedFields, fieldsOf, type AuthFields } from '../settings.ts'
import { backendAway, healthy, siteOnly } from '../status.ts'
import { useTitle } from '../useTitle.ts'
import { BackendCard } from '../components/Backend.tsx'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { projectDeleted, useSettingsForm, useUnsavedGuard, type MarkUnsaved } from './forms.tsx'
import { CopyButton, Dialog, Notice, Status } from '../components/ui.tsx'

export function SettingsPage(): ReactNode {
	const { ref = '' } = useParams()
	if (!isARef(ref)) return <UnknownProjectPage />
	// Keyed by the ref: what is typed and revealed for one project is never on another's page.
	return <Settings key={ref} ref={ref} />
}

function Settings({ ref }: { ref: string }): ReactNode {
	const shown = useProject(ref)
	const [unsavedCards, setUnsavedCards] = useState<Record<string, boolean>>({})
	const markUnsaved = useCallback<MarkUnsaved>(
		(card, unsaved) => setUnsavedCards((now) => (now[card] === unsaved ? now : { ...now, [card]: unsaved })),
		[],
	)
	const leaving = useUnsavedGuard(Object.values(unsavedCards).some(Boolean))
	useTitle(shown.data === undefined ? 'Settings' : `Settings of ${shown.data.name}`)

	return (
		<ProjectPage ref={ref} shown={shown} page="Settings">
			{(project) => (
				<>
					<General name={project.name} ref={project.ref} />
					{healthy(project.status) ? (
						<>
							<SignInAddresses ref={project.ref} markUnsaved={markUnsaved} />
							<APIKeys ref={project.ref} />
							<FunctionSecrets ref={project.ref} />
						</>
					) : siteOnly(project.status) || backendAway(project.status) ? null : (
						<section className="card">
							<p className="muted">
								The sign-in addresses, the keys and the secrets are here once the project is healthy: it is{' '}
								<Status status={project.status} />.
							</p>
						</section>
					)}
					{!siteOnly(project.status) && !backendAway(project.status) && <BackupsCard ref={project.ref} />}
					<BackendCard project={project} remove />
					<DeleteProject name={project.name} ref={project.ref} siteOnly={siteOnly(project.status)} />
					{leaving}
				</>
			)}
		</ProjectPage>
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

function BackupsCard({ ref }: { ref: string }): ReactNode {
	const backups = useQuery({ queryKey: ['backups', ref], queryFn: () => projectBackups(ref), retry: false })
	const setting = backups.data === undefined ? null : backupSetting(backups.data)
	return (
		<section className="card" aria-label="Backups">
			<h2>Backups</h2>
			<dl className="facts facts-words">
				<dt>Backups</dt>
				<dd>
					{setting !== null ? setting.value : backups.isError ? 'unknown' : <span className="skeleton skeleton-status" aria-hidden="true" />}
				</dd>
			</dl>
			{setting !== null && setting.warning !== null && <Notice kind="warning">{setting.warning}</Notice>}
		</section>
	)
}

function SignInAddresses({ ref, markUnsaved }: { ref: string; markUnsaved: MarkUnsaved }): ReactNode {
	const { config, fields, dirty, error, saved, busy, edit, save } = useSettingsForm<AuthFields>(
		ref,
		'sign-in addresses',
		markUnsaved,
		fieldsOf,
		changedFields,
		'the sign-in addresses were not saved',
	)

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

// What a delete takes with it: everything, or the site alone when there is no backend.
const goesWithAll = 'the database, the files, the functions and the site'
const goesWithASite = 'the site and its domains'

function DeleteProject({ name, ref, siteOnly }: { name: string; ref: string; siteOnly: boolean }): ReactNode {
	const [deleting, setDeleting] = useState(false)
	return (
		<section className="card card-danger">
			<div className="key-row">
				<div className="key-text">
					<h2>Delete {name}</h2>
					<p className="muted">{`${capitalized(siteOnly ? goesWithASite : goesWithAll)} go with it.`}</p>
				</div>
				<button type="button" className="button button-danger" onClick={() => setDeleting(true)}>
					Delete {name}
				</button>
			</div>
			{deleting && <DeleteDialog project={name} ref={ref} goes={siteOnly ? goesWithASite : goesWithAll} onClose={() => setDeleting(false)} />}
		</section>
	)
}

function capitalized(words: string): string {
	return words.charAt(0).toUpperCase() + words.slice(1)
}

function DeleteDialog({
	project,
	ref,
	goes,
	onClose,
}: {
	project: string
	ref: string
	goes: string
	onClose: () => void
}): ReactNode {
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
			// What the API answers now, so going back to the project finds it gone
			// without waiting for a read.
			client.setQueryData<Project>(['project', ref], (was) => was && { ...was, status: 'GOING_DOWN' })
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
					The project <span className="mono">{ref}</span> and everything in it is removed: {goes}. This cannot be
					undone.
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
