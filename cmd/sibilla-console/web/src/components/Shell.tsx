// The frame of every signed-in page: the site header, the project's menu and
// the project switcher. At phone width the menu folds behind one button.

import { useEffect, useState, type ReactNode } from 'react'
import { Link, NavLink, useNavigate } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { projects } from '../api.ts'
import { healthy } from '../status.ts'
import { menu, pagePath } from '../sections.ts'
import { useSession } from '../session.tsx'
import { Status } from './ui.tsx'

/** useProjects is the person's projects, shared by every page that lists them. */
export function useProjects() {
	return useQuery({ queryKey: ['projects'], queryFn: projects })
}

export function Shell({ ref: projectRef, children }: { ref?: string; children: ReactNode }): ReactNode {
	const { session, signOut } = useSession()
	const navigate = useNavigate()
	const listed = useProjects()
	const [menuOpen, setMenuOpen] = useState(false)

	// A new page starts with the menu folded, which is how it opens on a phone.
	useEffect(() => {
		setMenuOpen(false)
	}, [projectRef])

	const current = listed.data?.find((project) => project.ref === projectRef)

	return (
		<div className="shell">
			<header className="site-header">
				<Link className="brand" to="/projects">
					<img src="/static/mark.svg" alt="" width="16" height="16" />
					Sibilla
				</Link>
				<nav aria-label="Your account">
					<span className="email">{session?.email}</span>
					<Link to="/access-tokens">Access tokens</Link>
					<button
						type="button"
						className="button button-plain"
						onClick={() => {
							void signOut().then(() => navigate('/sign-in', { replace: true }))
						}}
					>
						Sign out
					</button>
				</nav>
			</header>
			<div className="shell-body" data-menu={projectRef !== undefined ? 'true' : 'false'}>
				{projectRef !== undefined && (
					<ProjectMenu
						ref={projectRef}
						status={current?.status ?? ''}
						projects={(listed.data ?? []).map((project) => ({ ref: project.ref, name: project.name }))}
						open={menuOpen}
						onToggle={() => setMenuOpen((wasOpen) => !wasOpen)}
					/>
				)}
				<main className="shell-main">{children}</main>
			</div>
		</div>
	)
}

function ProjectMenu({
	ref: projectRef,
	status,
	projects: listed,
	open,
	onToggle,
}: {
	ref: string
	status: string
	projects: { ref: string; name: string }[]
	open: boolean
	onToggle: () => void
}): ReactNode {
	const navigate = useNavigate()
	const current = listed.find((project) => project.ref === projectRef)
	const usable = healthy(status)

	return (
		<aside className="sidebar" data-open={open ? 'true' : 'false'} aria-label="The project">
			<button type="button" className="menu-toggle" aria-expanded={open} onClick={onToggle}>
				{open ? 'Close the menu' : 'Menu'}
			</button>
			<div className="switcher">
				<label htmlFor="project-switcher">Project</label>
				<select
					id="project-switcher"
					value={projectRef}
					onChange={(event) => navigate(`/projects/${event.target.value}`)}
				>
					{current === undefined && <option value={projectRef}>{projectRef}</option>}
					{listed.map((project) => (
						<option key={project.ref} value={project.ref}>
							{project.name}
						</option>
					))}
				</select>
			</div>
			{menu.map((group) => (
				<div className="menu-group" key={group.label}>
					<p>{group.label}</p>
					{group.sections.map((section) => {
						if (section.kind !== 'studio') {
							// The Site page is still one the server renders, so it is a
							// plain navigation: the application does not own that address.
							if (section.kind === 'server') {
								return (
									<a key={section.label} className="menu-entry" href={pagePath(projectRef, section)}>
										{section.label}
									</a>
								)
							}
							return (
								<NavLink key={section.label} className="menu-entry" to={pagePath(projectRef, section)} end>
									{section.label}
								</NavLink>
							)
						}
						if (!usable) {
							return (
								<span key={section.label} className="menu-entry" aria-disabled="true">
									{section.label}
									<span className="new-tab">Studio</span>
								</span>
							)
						}
						return (
							<a
								key={section.label}
								className="menu-entry"
								href={`/projects/${projectRef}/studio?section=${section.slug}`}
								target="_blank"
								rel="noreferrer"
							>
								{section.label}
								<span className="new-tab">
									Studio<span className="visually-hidden">, opens in a new tab</span> ↗
								</span>
							</a>
						)
					})}
				</div>
			))}
			{!usable && status !== '' && (
				<p className="menu-why">
					The backend opens once the project is healthy: it is <Status status={status} />.
				</p>
			)}
		</aside>
	)
}
