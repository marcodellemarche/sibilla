import { useQuery } from '@tanstack/react-query'
import { Navigate, Route, Routes, useNavigate, useParams } from 'react-router-dom'
import { api } from '@/lib/api'
import { useAuth } from '@/lib/auth'
import { Menu, Notice, SiteHeader } from '@/shell/ui'
import { StudioFrame } from '@/shell/studio-frame'
import { SignInPage } from '@/pages/sign-in'
import { ProjectsPage } from '@/pages/projects'
import { OverviewPage } from '@/pages/overview'
import { SettingsPage } from '@/pages/settings'
import { AuthenticationPage } from '@/pages/authentication'
import { DatabasePage } from '@/pages/database'

// The entries the console does not build itself open the matching self-hosted
// Studio page. The paths without /project/default in front (/sql/new and the
// rest) are the hosted dashboard's and answer 404 here.
const studioPages = {
  site: { path: '/project/default/settings/general', label: 'Site' },
  storage: { path: '/project/default/storage/buckets', label: 'Storage' },
  functions: { path: '/project/default/functions', label: 'Functions' },
  realtime: { path: '/project/default/realtime/settings', label: 'Realtime' },
}

export function App() {
  const { session, loading, signOut } = useAuth()
  const navigate = useNavigate()

  if (loading) {
    return <p className="p-6 text-[var(--sib-muted)]">Loading...</p>
  }
  if (!session) {
    return (
      <Routes>
        <Route path="*" element={<SignInPage />} />
      </Routes>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <SiteHeader
        email={session.email}
        onSignOut={async () => {
          await signOut()
          navigate('/sign-in', { replace: true })
        }}
      />
      <Routes>
        <Route path="/sign-in" element={<Navigate to="/projects" replace />} />
        <Route path="/projects" element={<Shell><ProjectsPage /></Shell>} />
        <Route path="/projects/:ref/*" element={<Shell><ProjectRoutes /></Shell>} />
        <Route path="*" element={<Navigate to="/projects" replace />} />
      </Routes>
    </div>
  )
}

function Shell({ children }: { children: React.ReactNode }) {
  return <main className="flex-1 overflow-auto p-4 md:p-6">{children}</main>
}

function ProjectRoutes() {
  const { ref = '' } = useParams()
  const project = useQuery({
    queryKey: ['project', ref],
    queryFn: () => api.project(ref),
    retry: false,
  })

  if (project.error) {
    return <Notice kind="danger">{project.error.message}</Notice>
  }

  return (
    <div className="flex h-full flex-col gap-4 md:flex-row md:gap-6">
      {/* Under md the menu is a row above the page: a 224 px sidebar on a 390 px
          screen leaves nothing for the content. */}
      <aside className="shrink-0 border-b pb-3 md:w-56 md:border-b-0 md:border-r md:pb-0 md:pr-4">
        <ProjectSwitcher current={project.data?.name ?? ref} />
        <Menu
          groups={[
            {
              title: 'App',
              items: [
                { to: `/projects/${ref}`, label: 'Overview' },
                { to: `/projects/${ref}/site`, label: 'Site' },
              ],
            },
            {
              title: 'Backend',
              items: [
                { to: `/projects/${ref}/database`, label: 'Database' },
                { to: `/projects/${ref}/authentication`, label: 'Authentication' },
                { to: `/projects/${ref}/storage`, label: 'Storage' },
                { to: `/projects/${ref}/functions`, label: 'Functions' },
                { to: `/projects/${ref}/realtime`, label: 'Realtime' },
              ],
            },
            {
              title: 'Project',
              items: [{ to: `/projects/${ref}/settings`, label: 'Settings' }],
            },
          ]}
        />
      </aside>
      <section className="min-w-0 flex-1 overflow-auto">
        <Routes>
          <Route index element={<OverviewPage project={project.data ?? emptyProject(ref)} />} />
          <Route path="database" element={<DatabasePage ref={ref} />} />
          <Route path="authentication" element={<AuthenticationPage ref={ref} />} />
          <Route path="settings" element={<SettingsPage ref={ref} />} />
          <Route path="site" element={<StudioInShell ref={ref} {...studioPages.site} />} />
          <Route path="storage" element={<StudioInShell ref={ref} {...studioPages.storage} />} />
          <Route path="functions" element={<StudioInShell ref={ref} {...studioPages.functions} />} />
          <Route path="realtime" element={<StudioInShell ref={ref} {...studioPages.realtime} />} />
        </Routes>
      </section>
    </div>
  )
}

// The menu entries this console does not build itself open the matching Studio
// page in the frame.
function StudioInShell({ ref: projectRef, path, label }: { ref: string; path: string; label: string }) {
  return (
    <div className="flex h-full flex-col">
      <h1 className="mb-4 border-b pb-4 text-[var(--sib-text-xl)] font-semibold">{label}</h1>
      <StudioFrame ref={projectRef} path={path} />
    </div>
  )
}

function ProjectSwitcher({ current }: { current: string }) {
  const projects = useQuery({ queryKey: ['projects'], queryFn: api.projects })
  const navigate = useNavigate()
  return (
    <label className="mb-4 flex flex-col gap-1 text-[var(--sib-text-xs)] text-[var(--sib-muted)]">
      Project
      <select
        className="rounded-[var(--sib-radius-sm)] border border-[var(--sib-control)] bg-[var(--sib-surface)] px-2 text-[var(--sib-text-sm)] text-[var(--sib-text)]"
        style={{ height: 'var(--sib-control-height)' }}
        value={current}
        onChange={(event) => {
          const chosen = projects.data?.find((project) => project.name === event.target.value)
          if (chosen) navigate(`/projects/${chosen.ref}`)
        }}
      >
        {(projects.data ?? []).map((project) => (
          <option key={project.ref} value={project.name}>
            {project.name}
          </option>
        ))}
        {projects.data?.some((project) => project.name === current) ? null : (
          <option value={current}>{current}</option>
        )}
      </select>
    </label>
  )
}

function emptyProject(ref: string) {
  return {
    id: ref,
    ref,
    name: ref,
    organization_id: '',
    organization_slug: '',
    region: '',
    created_at: new Date().toISOString(),
    status: 'COMING_UP',
  }
}
