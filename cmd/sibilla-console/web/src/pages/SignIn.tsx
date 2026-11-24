// The sign-in page: an email and a password, the API's refusal above the form,
// the password emptied and the email kept, and the page the person was going to.

import { useState, type FormEvent, type ReactNode } from 'react'
import { Navigate, useSearchParams } from 'react-router'
import { landingPath } from '../landing.ts'
import { useSession } from '../session.tsx'
import { Notice } from '../components/ui.tsx'

export function SignInPage(): ReactNode {
	const { session, loading, error, signIn } = useSession()
	const [params] = useSearchParams()
	const [email, setEmail] = useState('')
	const [password, setPassword] = useState('')
	const [busy, setBusy] = useState(false)
	const next = landingPath(params.get('next'))

	if (!loading && session !== null) return <Navigate to={next} replace />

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
				<img src="/static/mark.svg" alt="" width="16" height="16" />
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
