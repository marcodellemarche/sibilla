// The application's routes, and the one rule every page behind the sign-in
// follows: no session, no page.

import type { ReactNode } from 'react'
import { Navigate, useLocation, type RouteObject } from 'react-router'
import { useSession } from './session.tsx'
import { SignInPage } from './pages/SignIn.tsx'
import { ProjectsPage } from './pages/Projects.tsx'
import { OverviewPage } from './pages/Overview.tsx'
import { SitePage } from './pages/Site.tsx'
import { SettingsPage } from './pages/Settings.tsx'
import { StudioPage } from './pages/Studio.tsx'
import { MailPage } from './pages/Mail.tsx'
import { FunctionsPage } from './pages/Functions.tsx'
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

/** guarded is a page of the console, which nobody without a session sees. */
function guarded(element: ReactNode): ReactNode {
	return <RequireSession>{element}</RequireSession>
}

export const routes: RouteObject[] = [
	{ path: '/sign-in', element: <SignInPage /> },
	{ path: '/', element: <Navigate to="/projects" replace /> },
	{ path: '/projects', element: guarded(<ProjectsPage />) },
	{ path: '/projects/:ref', element: guarded(<OverviewPage />) },
	{ path: '/projects/:ref/site', element: guarded(<SitePage />) },
	{ path: '/projects/:ref/settings', element: guarded(<SettingsPage />) },
	{ path: '/projects/:ref/mail', element: guarded(<MailPage />) },
	{ path: '/projects/:ref/functions', element: guarded(<FunctionsPage />) },
	// The backend sections: each is its own page, so the browser's back and
	// forward go through the console and never through a spent ticket.
	...studioViews.map((view) => ({
		path: `/projects/:ref/${view.path}`,
		element: guarded(<StudioPage section={view.section} />),
	})),
	{ path: '/access-tokens', element: guarded(<AccessTokensPage />) },
	// A project's own address with anything after it is a page that does not
	// exist, not a project that does not: the ref is still a project's.
	{ path: '/projects/:ref/*', element: guarded(<NotFoundPage />) },
	{ path: '*', element: guarded(<NotFoundPage />) },
]
