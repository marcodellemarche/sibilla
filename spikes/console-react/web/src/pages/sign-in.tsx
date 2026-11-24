import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { useAuth } from '@/lib/auth'
import { ApiError } from '@/lib/api'
import { Button, Mark, Notice } from '@/shell/ui'

export function SignInPage() {
  const { signIn } = useAuth()
  const navigate = useNavigate()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    setBusy(true)
    try {
      await signIn(email, password)
      navigate('/projects', { replace: true })
    } catch (cause) {
      setError(cause instanceof ApiError ? cause.message : 'the console could not reach its server')
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="mx-auto flex h-full max-w-md flex-col justify-center px-6">
      <div className="mb-6 flex items-center gap-2">
        <Mark size={20} />
        <span className="text-[var(--sib-text-lg)] font-semibold">Sibilla</span>
      </div>
      {error ? <Notice kind="danger">{error}</Notice> : null}
      <form onSubmit={submit} className="flex flex-col gap-4">
        <label className="flex flex-col gap-1 text-[var(--sib-text-sm)]">
          Email
          <input
            type="email"
            name="email"
            autoComplete="username"
            required
            value={email}
            onChange={(event) => setEmail(event.target.value)}
            className="rounded-[var(--sib-radius-sm)] border border-[var(--sib-control)] bg-[var(--sib-surface)] px-3 text-[var(--sib-text)]"
            style={{ height: 'var(--sib-control-height)' }}
          />
        </label>
        <label className="flex flex-col gap-1 text-[var(--sib-text-sm)]">
          Password
          <input
            type="password"
            name="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
            className="rounded-[var(--sib-radius-sm)] border border-[var(--sib-control)] bg-[var(--sib-surface)] px-3 text-[var(--sib-text)]"
            style={{ height: 'var(--sib-control-height)' }}
          />
        </label>
        <Button type="submit" kind="primary" disabled={busy}>
          {busy ? 'Signing in...' : 'Sign in'}
        </Button>
      </form>
    </main>
  )
}
