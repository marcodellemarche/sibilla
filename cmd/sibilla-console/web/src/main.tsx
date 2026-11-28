// The application's entry point: the router, the query cache and the session.

import { StrictMode, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { createBrowserRouter, createHashRouter } from 'react-router'
import { RouterProvider } from 'react-router/dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { routes } from './App.tsx'
import { SessionProvider } from './session.tsx'
import './styles/tokens.ts'
import './styles/app.css'

const queries = new QueryClient({
	defaultOptions: {
		queries: {
			// A page asks again only when it has a reason to, so a failure is not
			// retried three times before it is shown.
			retry: false,
			refetchOnWindowFocus: false,
		},
	},
})

// `make demo` builds the tour: the same console against a made-up platform in
// the page. A production build has neither branch nor the code they import.
const demo = import.meta.env.MODE === 'demo'

const root = document.getElementById('root')
if (root === null) throw new Error('the page has no root element')
const mount = root

async function start(): Promise<void> {
	let bar: ReactNode = null
	if (demo) {
		const tour = await import('./demo/tour.ts')
		tour.installDemoPlatform()
		bar = <tour.DemoBar />
	}
	// A data router, not a `<BrowserRouter>`: the sign-in addresses ask before they
	// are left unsaved, and a blocker only works inside one. The tour is static
	// files under any path, so its pages live after the `#`.
	const router = demo ? createHashRouter(routes) : createBrowserRouter(routes)

	createRoot(mount).render(
		<StrictMode>
			{bar}
			<QueryClientProvider client={queries}>
				<SessionProvider>
					<RouterProvider router={router} />
				</SessionProvider>
			</QueryClientProvider>
		</StrictMode>,
	)
}

void start()
