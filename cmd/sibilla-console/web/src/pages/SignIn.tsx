// The sign-in page: an email and a password, the API's refusal above the form,
// the password emptied and the email kept, and the page the person was going to.

import { useState, type FormEvent, type ReactNode } from 'react'
import { Navigate, useSearchParams } from 'react-router'
import { landingPath } from '../landing.ts'
import { useSession } from '../session.tsx'
import { useTitle } from '../useTitle.ts'
import { Notice } from '../components/ui.tsx'

export function SignInPage(): ReactNode {
	const { session, loading, error, unreachable, signIn, retry } = useSession()
	const [params] = useSearchParams()
	const [email, setEmail] = useState('')
	const [password, setPassword] = useState('')
	const [busy, setBusy] = useState(false)
	const next = landingPath(params.get('next'))
	useTitle('Sign in')

	// A page the server renders is a full navigation: the router does not own it,
	// and a client-side route to it would end on the not-found page.
	if (!loading && session !== null) {
		return <Navigate to={next} replace />
	}

	// Until the answer is in, nobody knows whether the form is needed.
	if (loading) return <p className="shell-main muted">Loading…</p>

	// A console that cannot be asked is not a console nobody signed in to: saying
	// so is the difference between "sign in again" and "the platform is down".
	if (unreachable !== null) {
		return (
			<div className="sign-in">
				<p className="brand">
					<img src="/static/mark.svg" alt="" width="20" height="20" />
					Sibilla
				</p>
				<div className="page-header">
					<h1>The console is not reachable</h1>
				</div>
				<Notice kind="danger">{unreachable}</Notice>
				<button type="button" className="button button-secondary" onClick={retry}>
					Try again
				</button>
			</div>
		)
	}

	async function submit(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		setBusy(true)
		const signedIn = await signIn(email, password)
		setBusy(false)
		if (!signedIn) setPassword('')
	}

	return (
		<div className="sign-in">
			<p className="brand">
				<img src="/static/mark.svg" alt="" width="20" height="20" />
				Sibilla
			</p>
			<div className="page-header">
				<h1>Sign in</h1>
			</div>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			<form method="post" onSubmit={(event) => void submit(event)}>
				<div className="field">
					<label htmlFor="email">Email</label>
					<input
						id="email"
						name="email"
						type="email"
						autoComplete="username"
						required
						value={email}
						onChange={(event) => setEmail(event.target.value)}
					/>
				</div>
				<div className="field">
					<label htmlFor="password">Password</label>
					<input
						id="password"
						name="password"
						type="password"
						autoComplete="current-password"
						required
						value={password}
						onChange={(event) => setPassword(event.target.value)}
					/>
				</div>
				<button className="button button-primary" type="submit" disabled={busy}>
					{busy ? 'Signing in' : 'Sign in'}
				</button>
			</form>
			<p className="muted">There is no sign-up: an administrator creates accounts.</p>
		</div>
	)
}
