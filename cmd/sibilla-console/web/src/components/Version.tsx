// The platform's version, and the newest release with the command that installs
// it when there is one. The console never upgrades: that needs root on the host.

import { useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { consoleVersion } from '../api.ts'
import { CopyButton, Dialog } from './ui.tsx'

const upgradeCommand = 'sudo sibilla-upgrade'

export function Version(): ReactNode {
	const asked = useQuery({ queryKey: ['version'], queryFn: consoleVersion, staleTime: 60 * 60 * 1000, retry: false })
	const [open, setOpen] = useState(false)
	if (asked.data === undefined) return null
	const { version, latest, release_url: releaseURL } = asked.data

	if (latest === null) return <span className="version mono">{version}</span>
	return (
		<>
			<button type="button" className="version version-newer" onClick={() => setOpen(true)}>
				<span className="mono">{version}</span>
				<i aria-hidden="true" />
				<span>{latest} available</span>
			</button>
			{open && (
				<Dialog title={`Sibilla ${latest}`} onClose={() => setOpen(false)}>
					<dl className="facts">
						<dt>Running</dt>
						<dd className="mono">{version}</dd>
						<dt>Latest</dt>
						<dd className="mono">
							{releaseURL === null ? (
								latest
							) : (
								<a href={releaseURL} target="_blank" rel="noreferrer">
									{latest}
								</a>
							)}
						</dd>
					</dl>
					<div className="code-block">
						<span>{upgradeCommand}</span>
						<CopyButton value={upgradeCommand} label="Copy" />
					</div>
					<div className="dialog-actions">
						<button type="button" className="button button-secondary" onClick={() => setOpen(false)}>
							Close
						</button>
					</div>
				</Dialog>
			)}
		</>
	)
}
