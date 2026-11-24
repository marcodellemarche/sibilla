import { PageHeader } from '@/shell/ui'
import { UsersManager } from '@/platform-kit/components/supabase-manager/users'

// Authentication is Platform Kit's users section, unchanged.
export function AuthenticationPage({ ref: projectRef }: { ref: string }) {
  return (
    <div>
      <PageHeader title="Authentication" />
      <div className="rounded-[var(--sib-radius)] border bg-[var(--sib-surface)]">
        <UsersManager projectRef={projectRef} />
      </div>
    </div>
  )
}
