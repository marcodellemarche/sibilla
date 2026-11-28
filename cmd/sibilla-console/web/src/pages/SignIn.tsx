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
	// The tour accepts any sign-in, so it offers one instead of making the visitor guess.
	const tour = import.meta.env.MODE === 'demo'
	const [email, setEmail] = useState(tour ? 'visitor@example.com' : '')
	const [password, setPassword] = useState(tour ? 'demo' : '')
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
			<Door>
				<h1>The console is not reachable</h1>
				<Notice kind="danger">{unreachable}</Notice>
				<button type="button" className="button button-secondary" onClick={retry}>
					Try again
				</button>
			</Door>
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
		<Door>
			<h1>Sign in</h1>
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
		</Door>
	)
}

// Door is the frame of the page nobody signed in sees: the brand on the header's
// line, the card, and along the bottom the mark drawn large: Monte Sibilla, with
// the cave at its foot. The ridge is decorative, so it never carries a word's
// contrast.
function Door({ children }: { children: ReactNode }): ReactNode {
	return (
		<div className="door">
			<header className="site-header">
				<p className="brand">
					<img src={`${import.meta.env.BASE_URL}static/mark.svg`} alt="" width="20" height="20" />
					Sibilla
				</p>
			</header>
			<main className="door-main">
				<section className="card door-card">{children}</section>
			</main>
			<svg className="door-ridge" aria-hidden="true" viewBox="0 0 1440 240" preserveAspectRatio="xMaxYMax slice">
				<path
					className="ridge-back"
					d="M0 240 L0 190 L140 160 L260 182 L420 120 L560 172 L680 146 L820 186 L960 132 L1060 164 L1250 140 L1360 118 L1440 150 L1440 240 Z"
				/>
				<path className="ridge-front" d="M1000 240 L1122 58 L1182 144 L1212 115 L1300 240 Z" />
				<path className="door-cave" d="M1088 240 L1088 230 A22 18 0 0 1 1132 230 L1132 240 Z" />
			</svg>
		</div>
	)
}
