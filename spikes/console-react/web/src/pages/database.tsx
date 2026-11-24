import { useState } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { PageHeader } from '@/shell/ui'
import { SheetNavigationProvider, useSheetNavigation } from '@/platform-kit/contexts/SheetNavigationContext'
import { DatabaseManager } from '@/platform-kit/components/supabase-manager/database'
import { StudioFrame } from '@/shell/studio-frame'

// Database has two tabs: Platform Kit's tables section, and the stock Studio in
// a frame. They are the two answers the spike has to compare.
export function DatabasePage({ ref: projectRef }: { ref: string }) {
  const [tab, setTab] = useState<'platform-kit' | 'studio'>('platform-kit')

  return (
    <div className="flex h-full flex-col">
      <PageHeader title="Database">
        <div role="tablist" className="flex gap-1 rounded-[var(--sib-radius-sm)] border p-0.5">
          {(
            [
              ['platform-kit', 'Platform Kit'],
              ['studio', 'Studio'],
            ] as const
          ).map(([value, label]) => (
            <button
              key={value}
              role="tab"
              type="button"
              aria-selected={tab === value}
              onClick={() => setTab(value)}
              className={
                tab === value
                  ? 'rounded-[var(--sib-radius-sm)] bg-[var(--sib-raised)] px-3 py-1 text-[var(--sib-text-sm)] text-[var(--sib-text)]'
                  : 'rounded-[var(--sib-radius-sm)] px-3 py-1 text-[var(--sib-text-sm)] text-[var(--sib-muted)]'
              }
            >
              {label}
            </button>
          ))}
        </div>
      </PageHeader>
      {tab === 'platform-kit' ? (
        <PlatformKitDatabase ref={projectRef} />
      ) : (
        <StudioFrame ref={projectRef} path="/project/default/editor" />
      )}
    </div>
  )
}

// Platform Kit's database section expects the navigation and the query client
// its dialog sets up. The dialog itself is not used: the section sits in the
// page, not in a modal.
function PlatformKitDatabase({ ref: projectRef }: { ref: string }) {
  const [queryClient] = useState(() => new QueryClient())
  return (
    <QueryClientProvider client={queryClient}>
      <SheetNavigationProvider onStackEmpty={() => {}}>
        <div className="rounded-[var(--sib-radius)] border bg-[var(--sib-surface)]">
          <DatabaseSection ref={projectRef} />
        </div>
      </SheetNavigationProvider>
    </QueryClientProvider>
  )
}

function DatabaseSection({ ref: projectRef }: { ref: string }) {
  const { stack, popTo } = useSheetNavigation()
  const current = stack[stack.length - 1]
  return (
    <div>
      {stack.length > 1 ? (
        <div className="flex items-center gap-2 border-b px-4 py-2 text-[var(--sib-text-sm)]">
          <button
            type="button"
            onClick={() => popTo(stack.length - 2)}
            className="text-[var(--sib-link)] hover:underline"
          >
            Back
          </button>
          <span className="text-[var(--sib-muted)]">{current?.title}</span>
        </div>
      ) : null}
      {current ? current.component : <DatabaseManager projectRef={projectRef} />}
    </div>
  )
}
