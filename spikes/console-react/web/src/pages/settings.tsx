import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '@/lib/api'
import { Button, Notice, PageHeader } from '@/shell/ui'
import { SecretsManager } from '@/platform-kit/components/supabase-manager/secrets'

// Settings is Platform Kit's secrets section, unchanged, plus the sign-in
// addresses, which Platform Kit has no section for and our API does keep.
export function SettingsPage({ ref: projectRef }: { ref: string }) {
  return (
    <div>
      <PageHeader title="Settings" />
      <section className="rounded-[var(--sib-radius)] border bg-[var(--sib-surface)]">
        <SecretsManager projectRef={projectRef} />
      </section>
      <div className="mt-8">
        <SignInAddressesSection projectRef={projectRef} />
      </div>
    </div>
  )
}

function SignInAddressesSection({ projectRef }: { projectRef: string }) {
  const queryClient = useQueryClient()
  const config = useQuery({
    queryKey: ['auth-config', projectRef],
    queryFn: () => api.authConfig(projectRef),
  })
  const [siteURL, setSiteURL] = useState<string | null>(null)
  const [allowList, setAllowList] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)

  const save = useMutation({
    mutationFn: (body: Record<string, unknown>) => api.updateAuthConfig(projectRef, body),
    onSuccess: () => {
      setSaved(true)
      queryClient.invalidateQueries({ queryKey: ['auth-config', projectRef] })
    },
    onError: (cause: Error) => setError(cause.message),
  })

  const currentSite = siteURL ?? config.data?.site_url ?? ''
  const currentList = allowList ?? config.data?.uri_allow_list ?? ''

  return (
    <section>
      <h2 className="mb-1 text-[var(--sib-text-lg)] font-semibold">Sign-in addresses</h2>
      <p className="mb-4 text-[var(--sib-text-sm)] text-[var(--sib-muted)]">
        Where a magic link may send a person, and where the auth service sends everyone else.
      </p>
      {error ? <Notice kind="danger">{error}</Notice> : null}
      {saved && !save.isPending ? <Notice kind="success">The addresses are saved.</Notice> : null}
      {config.error ? <Notice kind="danger">{config.error.message}</Notice> : null}
      <form
        className="flex max-w-2xl flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault()
          setError('')
          setSaved(false)
          save.mutate({ site_url: currentSite, uri_allow_list: currentList })
        }}
      >
        <label className="flex flex-col gap-1 text-[var(--sib-text-sm)]">
          Site URL
          <input
            name="site_url"
            required
            value={currentSite}
            onChange={(event) => setSiteURL(event.target.value)}
            className="rounded-[var(--sib-radius-sm)] border border-[var(--sib-control)] bg-[var(--sib-surface)] px-3 mono text-[var(--sib-text)]"
            style={{ height: 'var(--sib-control-height)' }}
          />
        </label>
        <label className="flex flex-col gap-1 text-[var(--sib-text-sm)]">
          Redirect allow list, comma separated
          <input
            name="uri_allow_list"
            value={currentList}
            onChange={(event) => setAllowList(event.target.value)}
            className="rounded-[var(--sib-radius-sm)] border border-[var(--sib-control)] bg-[var(--sib-surface)] px-3 mono text-[var(--sib-text)]"
            style={{ height: 'var(--sib-control-height)' }}
          />
        </label>
        <div>
          <Button type="submit" kind="primary" disabled={save.isPending || config.isPending}>
            {save.isPending ? 'Saving...' : 'Save addresses'}
          </Button>
        </div>
      </form>
    </section>
  )
}
