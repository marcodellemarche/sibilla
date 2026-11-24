// The frame of every signed-in page: the top header on the pages without a
// project, the project's sidebar on the pages with one. At phone width the menu
// folds behind one button.

import { useEffect, useState, type ReactNode } from 'react'
import { Link, NavLink, useNavigate } from 'react-router'
import { healthy } from '../status.ts'
import { menu, pagePath, studioPath, type Section } from '../sections.ts'
import { useProjects, useProject } from '../queries.ts'
import { useSession } from '../session.tsx'
import { Status } from './ui.tsx'

export function Shell({ ref: projectRef, children }: { ref?: string; children: ReactNode }): ReactNode {
	const { session, signOut, signOutError } = useSession()
	const navigate = useNavigate()
	const listed = useProjects()
	const [menuOpen, setMenuOpen] = useState(false)

	// A new page starts with the menu folded, which is how it opens on a phone.
	useEffect(() => {
		setMenuOpen(false)
	}, [projectRef])

	async function leave(): Promise<void> {
		if (await signOut()) navigate('/sign-in', { replace: true })
	}

	return (
		<div className="shell" data-sidebar={projectRef !== undefined ? 'true' : 'false'}>
			{projectRef === undefined ? (
				<header className="site-header">
					<Link className="brand" to="/projects">
						<img src="/static/mark.svg" alt="" width="20" height="20" />
						Sibilla
					</Link>
					<nav aria-label="Your account">
						<span className="email">{session?.email}</span>
						<a href="/access-tokens">Access tokens</a>
						<button type="button" className="button button-secondary" onClick={() => void leave()}>
							Sign out
						</button>
					</nav>
				</header>
			) : (
				<ProjectMenu
					ref={projectRef}
					email={session?.email ?? ''}
					projects={(listed.data ?? []).map((project) => ({ ref: project.ref, name: project.name }))}
					open={menuOpen}
					onToggle={() => setMenuOpen((wasOpen) => !wasOpen)}
					onSignOut={() => void leave()}
				/>
			)}
			{signOutError !== null && (
				<div className="shell-notice">
					<p className="notice notice-danger" role="alert">
						<b>Error.</b> You are still signed in: {signOutError}
					</p>
				</div>
			)}
			<main className="shell-main">{children}</main>
		</div>
	)
}

function ProjectMenu({
	ref: projectRef,
	email,
	projects: listed,
	open,
	onToggle,
	onSignOut,
}: {
	ref: string
	email: string
	projects: { ref: string; name: string }[]
	open: boolean
	onToggle: () => void
	onSignOut: () => void
}): ReactNode {
	const navigate = useNavigate()
	// The menu's status is the page's own query, so the entries turn into links
	// as soon as the overview's poll sees the project healthy, with no reload.
	const shown = useProject(projectRef)
	const status = shown.data?.status ?? ''
	const usable = healthy(status)

	return (
		<aside className="sidebar" data-open={open ? 'true' : 'false'} aria-label="Project">
			{/* On a phone the brand and the button share the one row above the menu;
			    on a wider screen the button is not there at all. */}
			<div className="sidebar-top">
				<Link className="brand" to="/projects">
					<img src="/static/mark.svg" alt="" width="20" height="20" />
					<span>Sibilla</span>
				</Link>
				<button type="button" className="menu-toggle" aria-expanded={open} onClick={onToggle}>
					{open ? 'Close the menu' : 'Menu'}
				</button>
			</div>
			<div className="sidebar-body">
				{/* The switcher is a native select under its look, so the keyboard works. */}
				<div className="switcher">
					<label className="visually-hidden" htmlFor="project-switcher">
						Switch project
					</label>
					<select
						id="project-switcher"
						value={projectRef}
						onChange={(event) => navigate(`/projects/${event.target.value}`)}
					>
						{!listed.some((project) => project.ref === projectRef) && <option value={projectRef}>{projectRef}</option>}
						{listed.map((project) => (
							<option key={project.ref} value={project.ref}>
								{project.name}
							</option>
						))}
					</select>
					<span className="switcher-face" aria-hidden="true">
						<span className="switcher-text">
							<span className="switcher-name">{shown.data?.name ?? projectRef}</span>
							<span className="switcher-hint">Switch project</span>
						</span>
						<svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
							<path d="M5 6 L8 3 L11 6 M5 10 L8 13 L11 10" />
						</svg>
					</span>
				</div>
				{menu.map((group) => (
					<div className="menu-group" key={group.label}>
						<p>{group.label}</p>
						{group.sections.map((section) => (
							<MenuEntry key={section.label} section={section} ref={projectRef} usable={usable} />
						))}
					</div>
				))}
				{!usable && status !== '' && (
					<p className="menu-why">
						The backend opens once the project is healthy: it is <Status status={status} />.
					</p>
				)}
				<div className="sidebar-account">
					<span className="email">{email}</span>
					<a href="/access-tokens">Access tokens</a>
					<button type="button" className="button button-secondary" onClick={onSignOut}>
						Sign out
					</button>
				</div>
			</div>
		</aside>
	)
}

// icons are the menu's own drawings, the mockups' paths, one per entry.
const icons: Record<string, string> = {
	'': 'M2 13 L6 5 L9 10 L11 7 L14 13 Z',
	site: 'M2 3 H14 V13 H2 Z M2 6 H14',
	database: 'M3 4 C3 2 13 2 13 4 V12 C13 14 3 14 3 12 Z M3 4 C3 6 13 6 13 4 M3 8 C3 10 13 10 13 8',
	users: 'M8 8 A3 3 0 1 0 8 2 A3 3 0 1 0 8 8 M2 14 C2 9 14 9 14 14',
	storage: 'M2 4 H6 L8 6 H14 V13 H2 Z',
	functions: 'M6 3 L2 8 L6 13 M10 3 L14 8 L10 13',
	realtime: 'M9 1 L3 9 H8 L7 15 L13 7 H8 Z',
}

function MenuEntry({ section, ref, usable }: { section: Section; ref: string; usable: boolean }): ReactNode {
	const icon = (
		<svg aria-hidden="true" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round">
			<path d={icons[section.slug] ?? icons[''] ?? ''} />
		</svg>
	)
	if (section.kind === 'overview') {
		return (
			<NavLink className="menu-entry" to={pagePath(ref, section)} end>
				{icon}
				<span>{section.label}</span>
			</NavLink>
		)
	}
	if (section.kind === 'server') {
		// The Site page is one the server renders, so it is a full navigation: the
		// router does not own that address.
		return (
			<a className="menu-entry" href={pagePath(ref, section)}>
				{icon}
				<span>{section.label}</span>
			</a>
		)
	}
	if (!usable) {
		return (
			<span className="menu-entry" aria-disabled="true">
				{icon}
				<span>{section.label}</span>
				<span className="new-tab">Studio</span>
			</span>
		)
	}
	return (
		<a className="menu-entry" href={studioPath(ref, section)} target="_blank" rel="noreferrer">
			{icon}
			<span>{section.label}</span>
			<span className="new-tab">
				Studio<span className="visually-hidden">, opens in a new tab</span> ↗
			</span>
		</a>
	)
}
