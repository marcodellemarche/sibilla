import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, setCSRF, type Session } from '@/lib/api'

type AuthState = {
  session: Session | null
  loading: boolean
  signIn: (email: string, password: string) => Promise<void>
  signOut: () => Promise<void>
}

const AuthContext = createContext<AuthState | undefined>(undefined)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [session, setSession] = useState<Session | null>(null)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    let live = true
    api
      .session()
      .then((answer) => {
        if (!live) return
        setCSRF(answer.csrf)
        setSession(answer)
      })
      .catch(() => {
        if (live) setSession(null)
      })
      .finally(() => {
        if (live) setLoading(false)
      })
    return () => {
      live = false
    }
  }, [])

  const signIn = useCallback(async (email: string, password: string) => {
    const answer = await api.signIn(email, password)
    setCSRF(answer.csrf)
    setSession(answer)
  }, [])

  const signOut = useCallback(async () => {
    try {
      await api.signOut()
    } finally {
      setCSRF('')
      setSession(null)
    }
  }, [])

  const value = useMemo(() => ({ session, loading, signIn, signOut }), [session, loading, signIn, signOut])
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  const context = useContext(AuthContext)
  if (!context) throw new Error('useAuth must be used inside AuthProvider')
  return context
}
