// The projects page: one table per organization when there is more than one, a
// dialog that creates a project, and the commands that sign a machine in.

import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, createProject, organizations, projectSite, type Project } from '../api.ts'
import { relativeTime } from '../format.ts'
import { loginCommand } from '../platform.ts'
import { healthy } from '../status.ts'
import { useSession } from '../session.tsx'
import { Shell, useProjects } from '../components/Shell.tsx'
import { CopyRow, Dialog, Notice, PageHeader, Status } from '../components/ui.tsx'

export function ProjectsPage(): ReactNode {
	const { session } = useSession()
	const listed = useProjects()
	const organizationList = useQuery({ queryKey: ['organizations'], queryFn: organizations })
	const [creating, setCreating] = useState(false)

	const projects = listed.data ?? []
	const organizationsOf = organizationList.data ?? []
	// One organization needs no heading over its table; several need one each.
	const grouped =
		organizationsOf.length > 1
			? organizationsOf.map((organization) => ({
					organization,
					projects: projects.filter((project) => project.organization_slug === organization.id),
				}))
			: [{ organization: organizationsOf[0] ?? { id: '', name: '' }, projects }]

	return (
		<Shell>
			<PageHeader
				title="Projects"
				{...(organizationsOf.length === 1 && organizationsOf[0] !== undefined
					? { eyebrow: organizationsOf[0].name }
					: {})}
				actions={
					<button type="button" className="button button-primary" onClick={() => setCreating(true)}>
						New project
					</button>
				}
			/>
			{listed.isError && (
				<Notice kind="danger">{listed.error instanceof ApiError ? listed.error.message : 'the projects could not be read'}</Notice>
			)}
			{listed.isSuccess && projects.length === 0 && (
				<div className="empty">
					<p>This organization has no projects yet.</p>
					<p className="muted">A project is a backend of its own: a database, sign-in, storage and functions.</p>
				</div>
			)}
			{grouped.map(({ organization, projects: rows }) => (
				<section key={organization.id}>
					{grouped.length > 1 && <h2>{organization.name}</h2>}
					{rows.length > 0 && (
						<div className="table-scroll">
							<table>
								<thead>
									<tr>
										<th scope="col">Project</th>
										<th scope="col">Status</th>
										<th scope="col">Site</th>
										<th scope="col">Last deploy</th>
									</tr>
								</thead>
								<tbody>
									{rows.map((project) => (
										<ProjectRow key={project.ref} project={project} />
									))}
								</tbody>
							</table>
						</div>
					)}
				</section>
			))}
			<section className="card">
				<div className="card-header">
					<h2>From your terminal</h2>
				</div>
				<CopyRow value={loginCommand(session?.platform ?? '')} label="Copy" />
			</section>
			{creating && <CreateProjectDialog onClose={() => setCreating(false)} organizationSlug={organizationsOf[0]?.id ?? ''} />}
		</Shell>
	)
}

// ProjectRow is one project, and the site it serves when it has one. The site of
// a project is read on its own, so a failure there is a dash in its own cell and
// never hides the list.
function ProjectRow({ project }: { project: Project }): ReactNode {
	const site = useQuery({
		queryKey: ['site', project.ref],
		queryFn: () => projectSite(project.ref),
		enabled: healthy(project.status),
		staleTime: 30000,
		retry: false,
	})
	const live = site.data?.deploys.find((deploy) => deploy.live)

	return (
		<tr>
			<td>
				<Link to={`/projects/${project.ref}`}>{project.name}</Link>
				<div className="mono muted">{project.ref}</div>
			</td>
			<td>
				<Status status={project.status} />
			</td>
			<td>
				{site.data !== undefined ? (
					<a href={site.data.url} target="_blank" rel="noreferrer">
						{hostOf(site.data.url)}
					</a>
				) : (
					<span className="muted">{healthy(project.status) ? '—' : 'No site yet'}</span>
				)}
			</td>
			<td className="when">
				{live !== undefined ? relativeTime(live.created_at, new Date()) : <span className="muted">Never</span>}
			</td>
		</tr>
	)
}

// hostOf is an address without its scheme, which is what the table shows.
function hostOf(address: string): string {
	try {
		return new URL(address).host
	} catch {
		return address
	}
}

function CreateProjectDialog({ onClose, organizationSlug }: { onClose: () => void; organizationSlug: string }): ReactNode {
	const navigate = useNavigate()
	const client = useQueryClient()
	const [name, setName] = useState('')
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		setBusy(true)
		setError(null)
		try {
			const created = await createProject(organizationSlug, name.trim())
			await client.invalidateQueries({ queryKey: ['projects'] })
			navigate(`/projects/${created.ref}`)
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the project could not be created')
			setBusy(false)
		}
	}

	return (
		<Dialog title="New project" onClose={onClose}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="project-name">Name</label>
					<input
						id="project-name"
						name="name"
						type="text"
						required
						value={name}
						placeholder="notes"
						onChange={(event) => setName(event.target.value)}
					/>
				</div>
				<p className="muted">A name, and the project is installed in about a minute.</p>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button type="submit" className="button button-primary" disabled={busy || name.trim() === ''}>
						{busy ? 'Creating' : 'Create project'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}
