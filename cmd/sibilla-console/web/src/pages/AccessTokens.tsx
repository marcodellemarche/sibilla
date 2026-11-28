// The caller's access tokens: the list with the state of each, a dialog that
// makes one and shows its plaintext once, and a dialog that revokes one.

import { useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
	ApiError,
	accessTokens,
	createAccessToken,
	revokeAccessToken,
	type AccessToken,
	type CreatedToken,
} from '../api.ts'
import { relativeTime, utcTime } from '../format.ts'
import { expiries, retired, tokenState } from '../tokens.ts'
import { useTitle } from '../useTitle.ts'
import { Shell } from '../components/Shell.tsx'
import { CopyButton, Dialog, Notice, PageHeader } from '../components/ui.tsx'

export function AccessTokensPage(): ReactNode {
	const listed = useQuery({ queryKey: ['access-tokens'], queryFn: accessTokens, retry: false })
	// The plaintext lives here and nowhere else: not in the query cache, not in
	// storage, and it goes when the page is left or the person says it is copied.
	const [created, setCreated] = useState<CreatedToken | null>(null)
	const [creating, setCreating] = useState(false)
	const [revoking, setRevoking] = useState<AccessToken | null>(null)
	const [showRetired, setShowRetired] = useState(false)
	useTitle('Access tokens')
	const all = listed.data ?? []
	const hidden = retired(all, new Date())
	const shownTokens = showRetired ? all : all.filter((token) => !hidden.includes(token))

	return (
		<Shell>
			<div className="page-column">
				<PageHeader
					title="Access tokens"
					actions={
						<button type="button" className="button button-primary" onClick={() => setCreating(true)}>
							Create token
						</button>
					}
				/>
				{created !== null && <NewToken token={created} onDone={() => setCreated(null)} />}
				{listed.isError && (
					<Notice kind="danger">
						{listed.error instanceof ApiError ? listed.error.message : 'the access tokens could not be read'}{' '}
						<button type="button" className="button button-plain" onClick={() => void listed.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				{listed.data !== undefined && shownTokens.length === 0 && (
					<div className="empty">
						<p>No access tokens.</p>
					</div>
				)}
				{shownTokens.length > 0 && (
					<div className="table-scroll">
						<table>
							<thead>
								<tr>
									<th scope="col">Name</th>
									<th scope="col">Created</th>
									<th scope="col">Last used</th>
									<th scope="col">Expires</th>
									<th scope="col">State</th>
									<th scope="col">Action</th>
								</tr>
							</thead>
							<tbody>
								{shownTokens.map((token) => (
									<TokenRow key={token.id} token={token} onRevoke={() => setRevoking(token)} />
								))}
							</tbody>
						</table>
					</div>
				)}
				{hidden.length > 0 && (
					<button
						type="button"
						className="button button-plain retired-toggle"
						aria-pressed={showRetired}
						onClick={() => setShowRetired((was) => !was)}
					>
						{showRetired ? 'Hide revoked and expired' : `Show revoked and expired (${hidden.length})`}
					</button>
				)}
			</div>
			{creating && (
				<CreateTokenDialog
					onClose={() => setCreating(false)}
					onCreated={(token) => {
						setCreating(false)
						setCreated(token)
					}}
				/>
			)}
			{revoking !== null && (
				<RevokeTokenDialog token={revoking} onClose={() => setRevoking(null)} onRevoked={() => setRevoking(null)} />
			)}
		</Shell>
	)
}

/** NewToken shows a just-created token's plaintext, once. */
function NewToken({ token, onDone }: { token: CreatedToken; onDone: () => void }): ReactNode {
	return (
		<Notice kind="warning">
			<p>
				<b>Copy it now, it is shown once.</b> It is not kept anywhere: leaving this page loses it.
			</p>
			<div className="copy-row">
				<span className="copy-value mono">{token.access_token}</span>
				<CopyButton value={token.access_token} label="Copy" />
			</div>
			<button type="button" className="button button-secondary" onClick={onDone}>
				I copied it
			</button>
		</Notice>
	)
}

/** TokenRow is one token and its state, with the button that revokes it. */
function TokenRow({ token, onRevoke }: { token: AccessToken; onRevoke: () => void }): ReactNode {
	const state = tokenState(token, new Date())
	return (
		<tr>
			<td>{token.name}</td>
			<td className="when" title={utcTime(token.created_at)}>
				{relativeTime(token.created_at, new Date())}
			</td>
			<td className="when" title={token.last_used_at === null ? '' : utcTime(token.last_used_at)}>
				{token.last_used_at === null ? <span className="muted">never</span> : relativeTime(token.last_used_at, new Date())}
			</td>
			<td className="when" title={token.expires_at === null ? '' : utcTime(token.expires_at)}>
				{token.expires_at === null ? <span className="muted">never</span> : utcTime(token.expires_at)}
			</td>
			<td>
				<span className={`status status-${state === 'valid' ? 'healthy' : state === 'expired' ? 'failed' : 'removed'}`}>
					<i aria-hidden="true" />
					{state === 'valid' ? 'valid' : state === 'expired' ? 'expired' : 'revoked'}
				</span>
			</td>
			<td>
				{state !== 'revoked' && (
					<button type="button" className="button button-danger" onClick={onRevoke}>
						Revoke
					</button>
				)}
			</td>
		</tr>
	)
}

function CreateTokenDialog({
	onClose,
	onCreated,
}: {
	onClose: () => void
	onCreated: (token: CreatedToken) => void
}): ReactNode {
	const client = useQueryClient()
	const [name, setName] = useState('')
	const [hours, setHours] = useState(expiries[0]?.hours ?? 0)
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			const created = await createAccessToken(name.trim(), hours)
			await client.invalidateQueries({ queryKey: ['access-tokens'] })
			onCreated(created)
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the token could not be created')
			setBusy(false)
		}
	}

	return (
		<Dialog title="Create an access token" onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="token-name">Name</label>
					<input
						id="token-name"
						name="name"
						type="text"
						required
						autoComplete="off"
						value={name}
						onChange={(event) => setName(event.target.value)}
					/>
				</div>
				<div className="field">
					<label htmlFor="token-expiry">Expires in</label>
					<select id="token-expiry" value={hours} onChange={(event) => setHours(Number(event.target.value))}>
						{expiries.map((expiry) => (
							<option key={expiry.label} value={expiry.hours}>
								{expiry.label}
							</option>
						))}
					</select>
				</div>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || name.trim() === ''}>
						{busy ? 'Creating' : 'Create token'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}

function RevokeTokenDialog({
	token,
	onClose,
	onRevoked,
}: {
	token: AccessToken
	onClose: () => void
	onRevoked: () => void
}): ReactNode {
	const client = useQueryClient()
	const [busy, setBusy] = useState(false)
	const [error, setError] = useState<string | null>(null)

	async function revoke(): Promise<void> {
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			await revokeAccessToken(token.id)
			await client.invalidateQueries({ queryKey: ['access-tokens'] })
			onRevoked()
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the token could not be revoked')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Revoke ${token.name}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<p>
				The token <span className="mono">{token.name}</span> stops working at once, and this cannot be undone. A
				machine signed in with it has to be signed in again with a new one.
			</p>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={onClose}>
					Keep it
				</button>
				<button type="button" className="button button-danger" disabled={busy} onClick={() => void revoke()}>
					{busy ? 'Revoking' : `Revoke ${token.name}`}
				</button>
			</div>
		</Dialog>
	)
}
