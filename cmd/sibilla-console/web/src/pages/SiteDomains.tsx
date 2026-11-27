// The Site page's custom domains: each one with its state and the DNS record to
// set, a dialog that adds one, and a dialog that removes one.

import { useState, type FormEvent, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { addSiteDomain, ApiError, removeSiteDomain, siteDomains, type Domain } from '../api.ts'
import { dnsRecord, domainLimit, hostProblem, normalHost, signInAddress, stateLine } from '../domains.ts'
import { CopyButton, Dialog, Notice, Status } from '../components/ui.tsx'

export function SiteDomains({ ref }: { ref: string }): ReactNode {
	const domains = useQuery({
		queryKey: ['site-domains', ref],
		queryFn: () => siteDomains(ref),
		// A certificate arrives on its own, so a domain that is waiting is read
		// again every 10 s; one that is settled every minute.
		refetchInterval: (query) => (query.state.data?.some((domain) => domain.state === 'waiting') ? 10000 : 60000),
		refetchOnWindowFocus: 'always',
		retry: false,
	})
	const [adding, setAdding] = useState(false)
	const [removing, setRemoving] = useState<Domain | null>(null)
	const [done, setDone] = useState<string | null>(null)
	const list = domains.data ?? []

	return (
		<section className="card">
			<div className="card-header">
				<h2>Domains</h2>
				{domains.data !== undefined && (
					<button
						type="button"
						className="button button-secondary"
						disabled={list.length >= domainLimit}
						onClick={() => {
							setDone(null)
							setAdding(true)
						}}
					>
						Add domain
					</button>
				)}
			</div>
			<p className="muted">
				The site answers on a domain of yours too, with its own certificate, once a DNS record points the domain here.
			</p>
			{done !== null && <Notice kind="success">{done}</Notice>}
			{domains.isError && (
				<Notice kind="danger">
					{domains.error instanceof ApiError ? domains.error.message : 'the domains could not be read'}{' '}
					<button type="button" className="button button-plain" onClick={() => void domains.refetch()}>
						Try again
					</button>
				</Notice>
			)}
			{domains.data !== undefined && list.length === 0 && (
				<div className="empty">
					<p>No domain yet.</p>
					<p className="muted">A domain added here shows the DNS record to set for it.</p>
				</div>
			)}
			{list.length > 0 && (
				<div className="table-scroll">
					<table>
						<thead>
							<tr>
								<th scope="col">Domain</th>
								<th scope="col">State</th>
								<th scope="col">DNS record</th>
								<th scope="col">Action</th>
							</tr>
						</thead>
						<tbody>
							{list.map((domain) => (
								<DomainRow key={domain.host} ref={ref} domain={domain} onRemove={() => setRemoving(domain)} />
							))}
						</tbody>
					</table>
				</div>
			)}
			{list.length >= domainLimit && <p className="muted">A project has at most {domainLimit} domains.</p>}
			{adding && (
				<AddDomainDialog
					ref={ref}
					onClose={() => setAdding(false)}
					onAdded={(host) => {
						setAdding(false)
						setDone(`${host} is a domain of this site: set its DNS record below.`)
					}}
				/>
			)}
			{removing !== null && (
				<RemoveDomainDialog
					ref={ref}
					domain={removing}
					onClose={() => setRemoving(null)}
					onRemoved={() => {
						setDone(`${removing.host} is not a domain of this site any more.`)
						setRemoving(null)
					}}
				/>
			)}
		</section>
	)
}

function DomainRow({ ref, domain, onRemove }: { ref: string; domain: Domain; onRemove: () => void }): ReactNode {
	const line = stateLine(domain)
	return (
		<tr>
			<td className="mono">
				{domain.state === 'ready' ? (
					<a href={domain.url} target="_blank" rel="noreferrer">
						{domain.host}
					</a>
				) : (
					domain.host
				)}
			</td>
			<td className="when">
				<Status status={domain.state} />
				{line !== null && <div className="muted">{line}</div>}
				{domain.state === 'ready' && (
					<div className="muted">
						To sign in from it, add <span className="mono">{signInAddress(domain)}</span> to the sign-in addresses in{' '}
						<Link to={`/projects/${ref}/settings`}>Settings</Link>.
					</div>
				)}
			</td>
			<td className="when">
				<span className="mono">{dnsRecord(domain)}</span>
				<div className="muted">For the apex of a zone, an A record to the address of {domain.dns.value}.</div>
				<CopyButton value={domain.dns.value} label="Copy target" />
			</td>
			<td>
				<button type="button" className="button button-secondary" onClick={onRemove}>
					Remove
				</button>
			</td>
		</tr>
	)
}

function AddDomainDialog({
	ref,
	onClose,
	onAdded,
}: {
	ref: string
	onClose: () => void
	onAdded: (host: string) => void
}): ReactNode {
	const client = useQueryClient()
	const [host, setHost] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (busy) return
		const problem = hostProblem(host)
		if (problem !== null) {
			setError(problem)
			return
		}
		setBusy(true)
		setError(null)
		try {
			const added = await addSiteDomain(ref, normalHost(host))
			await client.invalidateQueries({ queryKey: ['site-domains', ref] })
			onAdded(added.host)
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the domain was not added')
			setBusy(false)
		}
	}

	return (
		<Dialog title="Add a domain" onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="domain-host">Domain</label>
					<input
						id="domain-host"
						name="host"
						type="text"
						required
						autoComplete="off"
						spellCheck={false}
						placeholder="app.example.com"
						value={host}
						onChange={(event) => setHost(event.target.value)}
					/>
				</div>
				<p className="muted">
					One host of a domain you control. Its certificate is asked for once the name resolves here.
				</p>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || normalHost(host) === ''}>
						{busy ? 'Adding' : 'Add domain'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}

function RemoveDomainDialog({
	ref,
	domain,
	onClose,
	onRemoved,
}: {
	ref: string
	domain: Domain
	onClose: () => void
	onRemoved: () => void
}): ReactNode {
	const client = useQueryClient()
	const [busy, setBusy] = useState(false)
	const [error, setError] = useState<string | null>(null)

	async function remove(): Promise<void> {
		if (busy) return
		setBusy(true)
		setError(null)
		try {
			await removeSiteDomain(ref, domain.host)
			await client.invalidateQueries({ queryKey: ['site-domains', ref] })
			onRemoved()
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the domain was not removed')
			setBusy(false)
		}
	}

	return (
		<Dialog title={`Remove ${domain.host}?`} onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<p>
				The site stops answering on <span className="mono">{domain.host}</span> at once. Its DNS record is yours to
				remove.
			</p>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={onClose}>
					Keep it
				</button>
				<button type="button" className="button button-danger" disabled={busy} onClick={() => void remove()}>
					{busy ? 'Removing' : `Remove ${domain.host}`}
				</button>
			</div>
		</Dialog>
	)
}
