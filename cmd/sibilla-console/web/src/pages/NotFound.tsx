// The two pages for what is not there: an unknown address, and a project that
// does not exist or that this person cannot see.

import type { ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { Shell } from '../components/Shell.tsx'
import { PageHeader } from '../components/ui.tsx'

export function NotFoundPage(): ReactNode {
	return (
		<Shell>
			<PageHeader title="This page does not exist" />
			<div className="empty">
				<p>The console has no page at this address.</p>
				<p>
					<Link to="/projects">Go to your projects</Link>
				</p>
			</div>
		</Shell>
	)
}

export function UnknownProjectPage(): ReactNode {
	const { ref = '' } = useParams()
	return (
		<Shell>
			<PageHeader title="No such project" />
			<div className="empty">
				<p>
					There is no project <span className="mono">{ref}</span> here, or it belongs to another organization.
				</p>
				<p>
					<Link to="/projects">Go to your projects</Link>
				</p>
			</div>
		</Shell>
	)
}
