// The Site page's app: its variables, the registry credentials it is pulled
// with, and the last lines it wrote. A value or a password goes in and is never
// read back.

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
	ApiError,
	appLogs,
	appRegistry,
	appVariables,
	changeAppVariables,
	clearAppRegistry,
	setAppRegistry,
	type AppRegistry,
	type AppVariable,
} from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import { Dialog, Notice } from '../components/ui.tsx'

export function SiteApp({ ref }: { ref: string }): ReactNode {
	return (
		<>
			<AppVariables ref={ref} />
			<AppRegistryCard ref={ref} />
			<AppLogs ref={ref} />
		</>
	)
}

function messageOf(failure: unknown, fallback: string): string {
	return failure instanceof ApiError ? failure.message : fallback
}

function When({ at }: { at: string }): ReactNode {
	return (
		<time dateTime={at} title={utcTime(at)}>
			{relativeTime(at, new Date())}
			<span className="visually-hidden"> ({utcTime(at)})</span>
		</time>
	)
}

// --- variables -------------------------------------------------------------------

function AppVariables({ ref }: { ref: string }): ReactNode {
	const listed = useQuery({ queryKey: ['app-env', ref], queryFn: () => appVariables(ref), retry: false })
	// editing is the name being replaced, '' for a new one.
	const [editing, setEditing] = useState<string | null>(null)
	const [removing, setRemoving] = useState<string | null>(null)
	const [done, setDone] = useState<string | null>(null)
	const names = (listed.data ?? []).map((variable) => variable.name)

	return (
		<section className="card" aria-labelledby="app-variables">
			<div className="card-header">
				<h2 id="app-variables">Variables</h2>
				<button
					type="button"
					className="button button-secondary"
					onClick={() => {
						setDone(null)
						setEditing('')
					}}
				>
					Add variable
				</button>
			</div>
			{done !== null && <Notice kind="success">{done}</Notice>}
			{listed.isError && (
				<Notice kind="danger">
					{messageOf(listed.error, 'the variables could not be read')}{' '}
					<button type="button" className="button button-plain" onClick={() => void listed.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			{listed.data !== undefined && listed.data.length === 0 && <p className="muted">No variables.</p>}
			{listed.data !== undefined && listed.data.length > 0 && (
				<ul className="secret-list">
					{listed.data.map((variable) => (
						<VariableRow
							key={variable.name}
							variable={variable}
							onReplace={() => {
								setDone(null)
								setEditing(variable.name)
							}}
							onRemove={() => {
								setDone(null)
								setRemoving(variable.name)
							}}
						/>
					))}
				</ul>
			)}
			{editing !== null && (
				<VariableDialog
					ref={ref}
					replacing={editing === '' ? null : editing}
					names={names}
					onClose={() => setEditing(null)}
					onSet={(name) => {
						setEditing(null)
						setDone(`${name} is set. The app restarts with it.`)
					}}
				/>
			)}
			{removing !== null && (
				<RemoveVariableDialog
					ref={ref}
					name={removing}
					onClose={() => setRemoving(null)}
					onRemoved={() => {
						setDone(`${removing} is removed. The app restarts without it.`)
						setRemoving(null)
					}}
				/>
			)}
		</section>
	)
}

function VariableRow({
	variable,
	onReplace,
	onRemove,
}: {
	variable: AppVariable
	onReplace: () => void
	onRemove: () => void
}): ReactNode {
	return (
		<li>
			<span className="mono secret-name">{variable.name}</span>
			<span className="muted when">
				set <When at={variable.updated_at} />
			</span>
			<span className="key-actions">
				<button type="button" className="button button-secondary" aria-label={`Replace ${variable.name}`} onClick={onReplace}>
					Replace
				</button>
				<button type="button" className="button button-danger" aria-label={`Remove ${variable.name}`} onClick={onRemove}>
					Remove
				</button>
			</span>
		</li>
	)
}

function VariableDialog({
	ref,
	replacing,
	names,
	onClose,
	onSet,
}: {
	ref: string
	replacing: string | null
	names: string[]
	onClose: () => void
	onSet: (name: string) => void
}): ReactNode {
	const client = useQueryClient()
	const [name, setName] = useState(replacing ?? '')
	const [value, setValue] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)
	const chosen = name.trim()
	const replaces = names.includes(chosen)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy || chosen === '') return
		setBusy(true)
		setError(null)
		try {
			const variables = await changeAppVariables(ref, { [chosen]: value }, [])
			client.setQueryData(['app-env', ref], variables)
			onSet(chosen)
		} catch (failure) {
			setError(messageOf(failure, 'the variable was not set'))
			setBusy(false)
		}
	}

	return (
		<Dialog title={replacing === null ? 'Add a variable' : `Replace ${replacing}`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="variable-name">Name</label>
					<input
						id="variable-name"
						name="name"
						type="text"
						className="mono"
						required
						readOnly={replacing !== null}
						autoComplete="off"
						autoCapitalize="characters"
						spellCheck={false}
						value={name}
						onChange={(event) => setName(event.target.value)}
					/>
				</div>
				<div className="field">
					<label htmlFor="variable-value">Value</label>
					<textarea
						id="variable-value"
						name="value"
						rows={3}
						autoComplete="off"
						spellCheck={false}
						value={value}
						onChange={(event) => setValue(event.target.value)}
					/>
				</div>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || chosen === ''}>
						{busy ? 'Saving' : replaces ? `Replace ${chosen}` : 'Add variable'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}

function RemoveVariableDialog({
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
			const variables = await changeAppVariables(ref, {}, [name])
			client.setQueryData(['app-env', ref], variables)
			onRemoved()
		} catch (failure) {
			setError(messageOf(failure, 'the variable was not removed'))
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Remove ${name}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<p>The app restarts without it, and the value cannot be read back.</p>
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

// --- registry credentials ----------------------------------------------------------

function AppRegistryCard({ ref }: { ref: string }): ReactNode {
	const read = useQuery({ queryKey: ['app-registry', ref], queryFn: () => appRegistry(ref), retry: false })
	const [setting, setSetting] = useState(false)
	const [clearing, setClearing] = useState<AppRegistry | null>(null)
	const [done, setDone] = useState<string | null>(null)
	const credentials = read.data ?? null

	return (
		<section className="card" aria-labelledby="app-registry">
			<div className="card-header">
				<h2 id="app-registry">Registry</h2>
				{read.data !== undefined && (
					<span className="key-actions">
						<button
							type="button"
							className="button button-secondary"
							onClick={() => {
								setDone(null)
								setSetting(true)
							}}
						>
							{credentials === null ? 'Set credentials' : 'Replace credentials'}
						</button>
						{credentials !== null && (
							<button
								type="button"
								className="button button-danger"
								onClick={() => {
									setDone(null)
									setClearing(credentials)
								}}
							>
								Remove credentials
							</button>
						)}
					</span>
				)}
			</div>
			{done !== null && <Notice kind="success">{done}</Notice>}
			{read.isError && (
				<Notice kind="danger">
					{messageOf(read.error, 'the credentials could not be read')}{' '}
					<button type="button" className="button button-plain" onClick={() => void read.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			{read.data === null && <p className="muted">No credentials.</p>}
			{credentials !== null && (
				<dl className="facts">
					<dt>Registry</dt>
					<dd>{credentials.registry}</dd>
					<dt>User</dt>
					<dd className="mono">{credentials.username}</dd>
					<dt>Set</dt>
					<dd>
						<When at={credentials.updated_at} />
					</dd>
				</dl>
			)}
			{setting && (
				<RegistryDialog
					ref={ref}
					current={credentials}
					onClose={() => setSetting(false)}
					onSet={(saved) => {
						setSetting(false)
						setDone(`The credentials for ${saved.registry} are set.`)
					}}
				/>
			)}
			{clearing !== null && (
				<ClearRegistryDialog
					ref={ref}
					registry={clearing.registry}
					onClose={() => setClearing(null)}
					onCleared={() => {
						setDone(`The credentials for ${clearing.registry} are removed.`)
						setClearing(null)
					}}
				/>
			)}
		</section>
	)
}

function RegistryDialog({
	ref,
	current,
	onClose,
	onSet,
}: {
	ref: string
	current: AppRegistry | null
	onClose: () => void
	onSet: (saved: AppRegistry) => void
}): ReactNode {
	const client = useQueryClient()
	const [registry, setRegistry] = useState(current?.registry ?? '')
	const [username, setUsername] = useState(current?.username ?? '')
	const [password, setPassword] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)
	const complete = registry.trim() !== '' && username.trim() !== '' && password !== ''

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy || !complete) return
		setBusy(true)
		setError(null)
		try {
			const saved = await setAppRegistry(ref, registry.trim(), username.trim(), password)
			client.setQueryData(['app-registry', ref], saved)
			onSet(saved)
		} catch (failure) {
			setError(messageOf(failure, 'the credentials were not set'))
			setBusy(false)
		}
	}

	return (
		<Dialog title="Registry credentials" onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="registry-host">Registry</label>
					<input
						id="registry-host"
						name="registry"
						type="text"
						className="mono"
						required
						autoComplete="off"
						autoCapitalize="none"
						spellCheck={false}
						placeholder="ghcr.io"
						value={registry}
						onChange={(event) => setRegistry(event.target.value)}
					/>
				</div>
				<div className="field">
					<label htmlFor="registry-user">User</label>
					<input
						id="registry-user"
						name="username"
						type="text"
						required
						autoComplete="off"
						autoCapitalize="none"
						spellCheck={false}
						value={username}
						onChange={(event) => setUsername(event.target.value)}
					/>
				</div>
				<div className="field">
					<label htmlFor="registry-password">Token</label>
					<input
						id="registry-password"
						name="password"
						type="password"
						required
						autoComplete="new-password"
						value={password}
						onChange={(event) => setPassword(event.target.value)}
					/>
				</div>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || !complete}>
						{busy ? 'Saving' : 'Save credentials'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}

function ClearRegistryDialog({
	ref,
	registry,
	onClose,
	onCleared,
}: {
	ref: string
	registry: string
	onClose: () => void
	onCleared: () => void
}): ReactNode {
	const client = useQueryClient()
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function clear(): Promise<void> {
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			await clearAppRegistry(ref)
			client.setQueryData(['app-registry', ref], null)
			onCleared()
		} catch (failure) {
			setError(messageOf(failure, 'the credentials were not removed'))
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Remove the credentials for ${registry}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<p>A private image on {registry} cannot be pulled without them.</p>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={onClose}>
					Keep them
				</button>
				<button type="button" className="button button-danger" disabled={busy} onClick={() => void clear()}>
					{busy ? 'Removing' : `Remove credentials for ${registry}`}
				</button>
			</div>
		</Dialog>
	)
}

// --- logs ------------------------------------------------------------------------

function AppLogs({ ref }: { ref: string }): ReactNode {
	const [previous, setPrevious] = useState(false)
	const logs = useQuery({
		queryKey: ['app-logs', ref, previous],
		queryFn: () => appLogs(ref, previous),
		retry: false,
		refetchOnWindowFocus: false,
	})
	const shown = useRef<HTMLPreElement>(null)

	// The newest line is the one that matters, so the block opens at its end.
	useEffect(() => {
		const block = shown.current
		if (block !== null) block.scrollTop = block.scrollHeight
	}, [logs.data])

	// A 404 is a run that is not there: no app running, or one that never restarted.
	const missing = logs.error instanceof ApiError && logs.error.status === 404 ? logs.error.message : null

	return (
		<section className="card" aria-labelledby="app-logs">
			<div className="card-header">
				<h2 id="app-logs">Logs</h2>
				<span className="key-actions">
					<span className="toggle-group" role="group" aria-label="Run">
						<button type="button" className="toggle" aria-pressed={!previous} onClick={() => setPrevious(false)}>
							Current
						</button>
						<button type="button" className="toggle" aria-pressed={previous} onClick={() => setPrevious(true)}>
							Previous
						</button>
					</span>
					<button
						type="button"
						className="button button-secondary"
						disabled={logs.isFetching}
						onClick={() => void logs.refetch()}
					>
						{logs.isFetching ? 'Refreshing' : 'Refresh'}
					</button>
				</span>
			</div>
			{logs.isError && missing === null && (
				<Notice kind="danger">{messageOf(logs.error, 'the logs could not be read')}</Notice>
			)}
			{missing !== null && <p className="muted">{missing}</p>}
			{logs.data !== undefined && !logs.isError && (
				logs.data.trim() === '' ? (
					<p className="muted">No lines.</p>
				) : (
					<pre className="app-logs" ref={shown} tabIndex={0} aria-label={previous ? 'Previous run' : 'Current run'}>
						{logs.data}
					</pre>
				)
			)}
		</section>
	)
}
