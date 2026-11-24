// The session of the page: who is signed in, and the sign-in and sign-out the
// shell offers. A 401 anywhere lands on the sign-in page; anything else that
// goes wrong is said as it is.

import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import {
	ApiError,
	forgetCSRF,
	getSession,
	onExpired,
	signIn as signInCall,
	signOut as signOutCall,
	type Session,
} from './api.ts'

type SessionState = {
	/** The session, or null when nobody is signed in. */
	session: Session | null
	/** loading is true until the first answer arrives. */
	loading: boolean
	/** error is the last failure of a sign-in, in the API's own words. */
	error: string | null
	/** unreachable is why the console could not be asked who is signed in. */
	unreachable: string | null
	/** signIn asks for a session and answers whether it got one. */
	signIn: (email: string, password: string) => Promise<boolean>
	/** signOut ends the session and answers whether the console did it. */
	signOut: () => Promise<boolean>
	/** signOutError is why the last sign-out did not happen. */
	signOutError: string | null
	/** retry asks the console again who is signed in. */
	retry: () => void
}

const SessionContext = createContext<SessionState | null>(null)

export function SessionProvider({ children }: { children: ReactNode }): ReactNode {
	const queries = useQueryClient()
	const [session, setSession] = useState<Session | null>(null)
	const [loading, setLoading] = useState(true)
	const [error, setError] = useState<string | null>(null)
	const [unreachable, setUnreachable] = useState<string | null>(null)
	const [signOutError, setSignOutError] = useState<string | null>(null)
	const [attempt, setAttempt] = useState(0)

	// A session that ends takes everything the pages read with it: the next
	// person in this tab must not see the first one's projects.
	const forgetSession = useCallback(() => {
		setSession(null)
		forgetCSRF()
		queries.clear()
	}, [queries])

	useEffect(() => {
		let live = true
		setLoading(true)
		setUnreachable(null)
		getSession()
			.then((found) => {
				if (!live) return
				queries.clear()
				setSession(found)
			})
			.catch((failure: unknown) => {
				if (!live) return
				// A 401 is the ordinary state of a page nobody signed in to; anything
				// else means the console could not be asked, which is not a sign-out.
				if (failure instanceof ApiError && failure.status === 401) {
					setSession(null)
					return
				}
				setUnreachable(failure instanceof ApiError ? failure.message : 'the console is not reachable')
			})
			.finally(() => {
				if (live) setLoading(false)
			})
		return () => {
			live = false
		}
	}, [attempt, queries])

	// Any 401 the API answers ends the session, wherever the page is.
	useEffect(() => onExpired(forgetSession), [forgetSession])

	const signIn = useCallback(
		async (email: string, password: string): Promise<boolean> => {
			setError(null)
			try {
				queries.clear()
				setSession(await signInCall(email, password))
				return true
			} catch (failure) {
				setError(failure instanceof ApiError ? failure.message : 'the console is not reachable')
				return false
			}
		},
		[queries],
	)

	const signOut = useCallback(async (): Promise<boolean> => {
		setSignOutError(null)
		try {
			await signOutCall()
			forgetSession()
			return true
		} catch (failure) {
			// The console did not revoke the token, so the session and its token are
			// still there: the person stays signed in and the message says why.
			setSignOutError(failure instanceof ApiError ? failure.message : 'the console is not reachable')
			return false
		}
	}, [forgetSession])

	const retry = useCallback(() => setAttempt((was) => was + 1), [])

	const value = useMemo(
		() => ({ session, loading, error, unreachable, signIn, signOut, signOutError, retry }),
		[session, loading, error, unreachable, signIn, signOut, signOutError, retry],
	)
	return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>
}

export function useSession(): SessionState {
	const state = useContext(SessionContext)
	if (state === null) throw new Error('useSession is used outside the session provider')
	return state
}
