// The application's routes, and the one rule every page behind the sign-in
// follows: no session, no page.

import type { ReactNode } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router'
import { useSession } from './session.tsx'
import { SignInPage } from './pages/SignIn.tsx'
import { ProjectsPage } from './pages/Projects.tsx'
import { OverviewPage } from './pages/Overview.tsx'
import { SitePage } from './pages/Site.tsx'
import { SettingsPage } from './pages/Settings.tsx'
import { StudioPage } from './pages/Studio.tsx'
import { studioViews } from './studio.ts'
import { AccessTokensPage } from './pages/AccessTokens.tsx'
import { NotFoundPage } from './pages/NotFound.tsx'

/** RequireSession sends a person without a session to the sign-in page. */
function RequireSession({ children }: { children: ReactNode }): ReactNode {
	const { session, loading, unreachable } = useSession()
	const location = useLocation()
	if (loading) return <p className="shell-main muted">Loading…</p>
	// A console that cannot be asked says so on the sign-in page, which is where
	// the retry is; a 401 is a session that is over.
	if (unreachable !== null) return <SignInPage />
	if (session === null) {
		return <Navigate to={`/sign-in?next=${encodeURIComponent(location.pathname)}`} replace />
	}
	return children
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
			<Route
				path="/projects/:ref/site"
				element={
					<RequireSession>
						<SitePage />
					</RequireSession>
				}
			/>
			<Route
				path="/projects/:ref/settings"
				element={
					<RequireSession>
						<SettingsPage />
					</RequireSession>
				}
			/>
			{/* The backend sections: each is its own page, so the browser's back and
			    forward go through the console and never through a spent ticket. */}
			{studioViews.map((view) => (
				<Route
					key={view.path}
					path={`/projects/:ref/${view.path}`}
					element={
						<RequireSession>
							<StudioPage section={view.section} />
						</RequireSession>
					}
				/>
			))}
			<Route
				path="/access-tokens"
				element={
					<RequireSession>
						<AccessTokensPage />
					</RequireSession>
				}
			/>
			{/* A project's own address with anything after it is a page that does
			    not exist, not a project that does not: the ref is still a project's. */}
			<Route
				path="/projects/:ref/*"
				element={
					<RequireSession>
						<NotFoundPage />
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
