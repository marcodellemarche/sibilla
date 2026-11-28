// The projects page: one table per organization when there is more than one, a
// dialog that creates a project, and the command that signs a machine in.

import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, createProject, organizations, projectSite, type Project } from '../api.ts'
import { relativeTime } from '../format.ts'
import { loginCommand } from '../platform.ts'
import { serving } from '../site.ts'
import { siteOpen } from '../status.ts'
import { useSession } from '../session.tsx'
import { useProjects } from '../queries.ts'
import { useTitle } from '../useTitle.ts'
import { Shell } from '../components/Shell.tsx'
import { CopyButton, Dialog, Notice, PageHeader, Status } from '../components/ui.tsx'

export function ProjectsPage(): ReactNode {
	const { session } = useSession()
	const listed = useProjects()
	const organizationList = useQuery({ queryKey: ['organizations'], queryFn: organizations, retry: false })
	const [creating, setCreating] = useState(false)
	useTitle('Projects')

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
			<div className="page-column">
				<PageHeader
					title="Projects"
					{...(organizationsOf.length === 1 && organizationsOf[0] !== undefined ? { eyebrow: organizationsOf[0].name } : {})}
					actions={
						<button
							type="button"
							className="button button-primary"
							onClick={() => setCreating(true)}
							disabled={organizationList.isPending || organizationsOf.length === 0}
						>
							New project
						</button>
					}
				/>
				{listed.isError && (
					<Notice kind="danger">
						{listed.error instanceof ApiError ? listed.error.message : 'the projects could not be read'}{' '}
						<button type="button" className="button button-plain" onClick={() => void listed.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				{/* The dialog needs to know where the project goes: a failure here is
				    said, and the button that would post an empty slug is off. */}
				{organizationList.isError && (
					<Notice kind="danger">
						{organizationList.error instanceof ApiError
							? organizationList.error.message
							: 'the organizations could not be read'}{' '}
						<button type="button" className="button button-plain" onClick={() => void organizationList.refetch()}>
							Try again
						</button>
					</Notice>
				)}
				{listed.isSuccess && projects.length === 0 && (
					<div className="empty">
						<p>This organization has no projects yet.</p>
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
				<section className="terminal-card">
					<h2>From your terminal</h2>
					<code>{loginCommand(session?.platform ?? '')}</code>
					<CopyButton value={loginCommand(session?.platform ?? '')} label="Copy" />
				</section>
			</div>
			{creating && (
				<CreateProjectDialog
					organizations={organizationsOf}
					onClose={() => setCreating(false)}
				/>
			)}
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
		enabled: siteOpen(project.status),
		staleTime: 30000,
		retry: false,
	})
	const live = site.data?.deploys.find((deploy) => deploy.live)

	return (
		<tr>
			<td>
				<Link className="row-name" to={`/projects/${project.ref}`}>
					{project.name}
				</Link>
				<div className="mono muted">{project.ref}</div>
			</td>
			<td>
				<Status status={project.status} />
			</td>
			<td className="site-cell">
				{site.data !== undefined && serving(site.data) ? (
					<a href={site.data.url} target="_blank" rel="noreferrer">
						{hostOf(site.data.url)}
					</a>
				) : (
					<span className="muted">{site.isError ? '—' : 'No site yet'}</span>
				)}
			</td>
			<td className="when">
				{live !== undefined ? (
					relativeTime(live.created_at, new Date())
				) : (
					// A site that could not be read says nothing about the deploys, so
					// its last deploy is a dash and not "Never".
					<span className="muted">{site.isError || serving(site.data) ? '—' : 'Never'}</span>
				)}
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

function CreateProjectDialog({
	organizations: choices,
	onClose,
}: {
	organizations: { id: string; name: string }[]
	onClose: () => void
}): ReactNode {
	const navigate = useNavigate()
	const client = useQueryClient()
	const [name, setName] = useState('')
	const [organization, setOrganization] = useState(choices[0]?.id ?? '')
	const [backend, setBackend] = useState(true)
	const [error, setError] = useState<string | null>(null)
	const [busy, setBusy] = useState(false)

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		setBusy(true)
		setError(null)
		try {
			const created = await createProject(organization, name.trim(), backend)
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
						onChange={(event) => setName(event.target.value)}
					/>
				</div>
				{/* Which organization it goes in is a question only when there is more
				    than one answer to it. */}
				{choices.length > 1 && (
					<div className="field">
						<label htmlFor="project-organization">Organization</label>
						<select
							id="project-organization"
							value={organization}
							onChange={(event) => setOrganization(event.target.value)}
						>
							{choices.map((one) => (
								<option key={one.id} value={one.id}>
									{one.name}
								</option>
							))}
						</select>
					</div>
				)}
				<label className="field-switch" htmlFor="project-backend">
					<span>Backend</span>
					<input
						id="project-backend"
						name="backend"
						type="checkbox"
						role="switch"
						checked={backend}
						onChange={(event) => setBackend(event.target.checked)}
					/>
				</label>
				<div className="dialog-actions">
					<button type="button" className="button button-secondary" onClick={onClose}>
						Cancel
					</button>
					<button
						type="submit"
						className="button button-primary"
						disabled={busy || name.trim() === '' || organization === ''}
					>
						{busy ? 'Creating' : 'Create project'}
					</button>
				</div>
			</form>
		</Dialog>
	)
}
