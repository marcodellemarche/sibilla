// The session of the page: who is signed in, and the sign-in and sign-out the
// shell offers. A 401 anywhere lands on the sign-in page.

import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { ApiError, getSession, onExpired, signIn as signInCall, signOut as signOutCall, type Session } from './api.ts'

type SessionState = {
	/** The session, or null when nobody is signed in yet. */
	session: Session | null
	/** loading is true until the first answer arrives. */
	loading: boolean
	/** error is why the last sign-in was refused, in the API's own words. */
	error: string | null
	/** signIn asks for a session and answers whether it got one. */
	signIn: (email: string, password: string) => Promise<boolean>
	signOut: () => Promise<void>
}

const SessionContext = createContext<SessionState | null>(null)

export function SessionProvider({ children }: { children: ReactNode }): ReactNode {
	const [session, setSession] = useState<Session | null>(null)
	const [loading, setLoading] = useState(true)
	const [error, setError] = useState<string | null>(null)

	useEffect(() => {
		let live = true
		getSession()
			.then((found) => {
				if (live) setSession(found)
			})
			.catch(() => {
				// No session is the ordinary state of a page nobody signed in to.
			})
			.finally(() => {
				if (live) setLoading(false)
			})
		return () => {
			live = false
		}
	}, [])

	// Any 401 the API answers ends the session, wherever the page is.
	useEffect(() => onExpired(() => setSession(null)), [])

	const signIn = useCallback(async (email: string, password: string): Promise<boolean> => {
		setError(null)
		try {
			setSession(await signInCall(email, password))
			return true
		} catch (failure) {
			setError(failure instanceof ApiError ? failure.message : 'the console is not reachable')
			return false
		}
	}, [])

	const signOut = useCallback(async (): Promise<void> => {
		try {
			await signOutCall()
		} finally {
			setSession(null)
		}
	}, [])

	const value = useMemo(
		() => ({ session, loading, error, signIn, signOut }),
		[session, loading, error, signIn, signOut],
	)
	return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>
}

export function useSession(): SessionState {
	const state = useContext(SessionContext)
	if (state === null) throw new Error('useSession is used outside the session provider')
	return state
}
