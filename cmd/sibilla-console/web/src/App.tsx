// The application's routes, and the one rule every page behind the sign-in
// follows: no session, no page.

import { useEffect, type ReactNode } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router'
import { useSession } from './session.tsx'
import { SignInPage } from './pages/SignIn.tsx'
import { ProjectsPage } from './pages/Projects.tsx'
import { OverviewPage } from './pages/Overview.tsx'
import { NotFoundPage, UnknownProjectPage } from './pages/NotFound.tsx'

/** RequireSession sends a person without a session to the sign-in page. */
function RequireSession({ children }: { children: ReactNode }): ReactNode {
	const { session, loading } = useSession()
	const location = useLocation()
	if (loading) return <p className="shell-main muted">Loading…</p>
	if (session === null) {
		return <Navigate to={`/sign-in?next=${encodeURIComponent(location.pathname)}`} replace />
	}
	return children
}

/** useTitle sets the browser tab's title, which is the page's own. */
export function useTitle(title: string): void {
	useEffect(() => {
		document.title = `${title} · Sibilla`
	}, [title])
}

export function App(): ReactNode {
	return (
		<Routes>
			<Route path="/sign-in" element={<SignInPage />} />
			<Route path="/" element={<Navigate to="/projects" replace />} />
			<Route
				path="/projects"
				element={
					<RequireSession>
						<ProjectsPage />
					</RequireSession>
				}
			/>
			<Route
				path="/projects/:ref"
				element={
					<RequireSession>
						<OverviewPage />
					</RequireSession>
				}
			/>
			{/* A ref that is not 20 letters is not a project's page, so it does not
			    reach the project's own page at all. */}
			<Route
				path="/projects/:ref/*"
				element={
					<RequireSession>
						<UnknownProjectPage />
					</RequireSession>
				}
			/>
			<Route
				path="*"
				element={
					<RequireSession>
						<NotFoundPage />
					</RequireSession>
				}
			/>
		</Routes>
	)
}
