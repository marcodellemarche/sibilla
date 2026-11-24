import { NavLink } from 'react-router-dom'
import { cn } from '@/lib/utils'

// The shell's parts, in the design system's vocabulary: the site header, the
// left menu, a status, a notice. They are ours, not Platform Kit's.

export function Mark({ size = 16 }: { size?: number }) {
  return <img src="/mark.svg" alt="" width={size} height={size} className="shrink-0" />
}

export function SiteHeader({ email, onSignOut }: { email: string; onSignOut: () => void }) {
  return (
    <header className="flex h-12 shrink-0 items-center gap-3 border-b px-6">
      <a href="/projects" className="flex items-center gap-2 no-underline">
        <Mark />
        <span className="text-[var(--sib-text-sm)] font-semibold text-[var(--sib-text)]">Sibilla</span>
      </a>
      <div className="ml-auto flex items-center gap-4 text-[var(--sib-text-sm)]">
        <span className="hidden text-[var(--sib-muted)] sm:inline">{email}</span>
        <button
          type="button"
          onClick={onSignOut}
          className="text-[var(--sib-link)] underline-offset-4 hover:underline"
        >
          Sign out
        </button>
      </div>
    </header>
  )
}

export function PageHeader({ title, children }: { title: string; children?: React.ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-3 border-b pb-4">
      <h1 className="m-0 text-[var(--sib-text-xl)] font-semibold leading-tight text-[var(--sib-text)]">
        {title}
      </h1>
      {children ? <div className="flex items-center gap-2">{children}</div> : null}
    </div>
  )
}

type MenuItem = { to: string; label: string }
type MenuGroup = { title: string; items: MenuItem[] }

export function Menu({ groups }: { groups: MenuGroup[] }) {
  return (
    <nav className="flex flex-wrap gap-x-6 gap-y-3 md:flex-col md:gap-5 md:p-4">
      {groups.map((group) => (
        <div key={group.title}>
          <div className="mb-1 px-2 text-[var(--sib-text-xs)] text-[var(--sib-muted)] md:mb-2">
            {group.title}
          </div>
          <ul className="m-0 flex list-none flex-wrap gap-0.5 p-0 md:flex-col">
            {group.items.map((item) => (
              <li key={item.to}>
                <NavLink
                  to={item.to}
                  className={({ isActive }) =>
                    cn(
                      'block rounded-[var(--sib-radius-sm)] px-2 py-1.5 text-[var(--sib-text-sm)] no-underline',
                      isActive
                        ? 'bg-[var(--sib-raised)] text-[var(--sib-text)]'
                        : 'text-[var(--sib-muted)] hover:bg-[var(--sib-raised)] hover:text-[var(--sib-text)]',
                    )
                  }
                >
                  {item.label}
                </NavLink>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </nav>
  )
}

const statusColors: Record<string, string> = {
  ACTIVE_HEALTHY: 'var(--sib-success)',
  ACTIVE_UNHEALTHY: 'var(--sib-danger)',
  INACTIVE: 'var(--sib-muted)',
  COMING_UP: 'var(--sib-info)',
  UPGRADING: 'var(--sib-info)',
  GOING_DOWN: 'var(--sib-info)',
  PAUSING: 'var(--sib-info)',
  RESTORING: 'var(--sib-info)',
  PAUSED: 'var(--sib-muted)',
}

const statusWords: Record<string, string> = {
  ACTIVE_HEALTHY: 'healthy',
  ACTIVE_UNHEALTHY: 'failed',
  INACTIVE: 'removed',
  COMING_UP: 'coming up',
  UPGRADING: 'upgrading',
  GOING_DOWN: 'going down',
  PAUSING: 'going down',
  RESTORING: 'coming up',
  PAUSED: 'removed',
}

export function Status({ status }: { status: string }) {
  const color = statusColors[status] ?? 'var(--sib-muted)'
  const word = statusWords[status] ?? status.toLowerCase().replace(/_/g, ' ')
  return (
    <span className="inline-flex items-center gap-2 text-[var(--sib-text-sm)] text-[var(--sib-text)]">
      <span
        aria-hidden="true"
        className="inline-block rounded-[var(--sib-radius-pill)]"
        style={{ width: 'var(--sib-dot)', height: 'var(--sib-dot)', background: color }}
      />
      {word}
    </span>
  )
}

export function Notice({ kind, children }: { kind: 'info' | 'success' | 'warning' | 'danger'; children: React.ReactNode }) {
  const color = `var(--sib-${kind})`
  const word = { info: 'Info', success: 'Done', warning: 'Warning', danger: 'Error' }[kind]
  return (
    <div
      role={kind === 'danger' ? 'alert' : 'status'}
      className="mb-4 rounded-[var(--sib-radius-sm)] border bg-[var(--sib-raised)] px-3 py-2 text-[var(--sib-text-sm)]"
      style={{ borderColor: color }}
    >
      <strong className="font-semibold" style={{ color }}>
        {word}
      </strong>{' '}
      {children}
    </div>
  )
}

export function Button({
  children,
  kind = 'secondary',
  ...rest
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { kind?: 'primary' | 'secondary' | 'danger' }) {
  const styles = {
    primary: 'border border-transparent bg-[var(--sib-primary)] text-[var(--sib-on-primary)]',
    secondary: 'border border-[var(--sib-control)] bg-[var(--sib-surface)] text-[var(--sib-text)]',
    danger: 'bg-[var(--sib-surface)] text-[var(--sib-danger)] border border-[var(--sib-danger)]',
  }[kind]
  return (
    <button
      type="button"
      {...rest}
      className={cn(
        'inline-flex items-center justify-center gap-2 rounded-[var(--sib-radius-sm)] px-3 text-[var(--sib-text-sm)] disabled:opacity-50',
        styles,
      )}
      style={{ height: 'var(--sib-control-height)' }}
    >
      {children}
    </button>
  )
}
