// The application's entry point: the router, the query cache and the session.

import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from './App.tsx'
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

const root = document.getElementById('root')
if (root === null) throw new Error('the page has no root element')

createRoot(root).render(
	<StrictMode>
		<QueryClientProvider client={queries}>
			<BrowserRouter>
				<SessionProvider>
					<App />
				</SessionProvider>
			</BrowserRouter>
		</QueryClientProvider>
	</StrictMode>,
)
