import { useQuery } from '@tanstack/react-query'
import { api, type Project } from '@/lib/api'
import { Notice, PageHeader, Status } from '@/shell/ui'

// Overview shows the project itself: what it is, where it answers and the key a
// frontend needs. The publishable key is only there once the project is
// healthy, which is when the API answers it.
export function OverviewPage({ project }: { project: Project }) {
  const keys = useQuery({
    queryKey: ['api-keys', project.ref],
    queryFn: () => api.apiKeys(project.ref),
    retry: false,
  })
  const config = useQuery({ queryKey: ['config'], queryFn: api.config, staleTime: Infinity })
  const publishable = keys.data?.find((key) => key.type === 'publishable')
  const projectURL = projectURLOf(config.data?.projectBase, project.ref)

  return (
    <div>
      <PageHeader title={project.name}>
        <Status status={project.status} />
      </PageHeader>
      <dl className="grid grid-cols-1 gap-x-4 gap-y-3 text-[var(--sib-text-sm)] sm:grid-cols-[160px_1fr]">
        <dt className="text-[var(--sib-muted)]">Ref</dt>
        <dd className="m-0 mono">{project.ref}</dd>
        <dt className="text-[var(--sib-muted)]">Status</dt>
        <dd className="m-0">
          <Status status={project.status} />
        </dd>
        <dt className="text-[var(--sib-muted)]">URL</dt>
        <dd className="m-0 mono break-all">{projectURL}</dd>
        <dt className="text-[var(--sib-muted)]">Publishable key</dt>
        <dd className="m-0 mono break-all">
          {keys.isPending ? 'Loading...' : null}
          {publishable?.api_key ?? (keys.error ? `Not available: ${keys.error.message}` : 'not available')}
        </dd>
        <dt className="text-[var(--sib-muted)]">Database</dt>
        <dd className="m-0 mono break-all">{project.database?.host ?? 'unknown'}</dd>
      </dl>
      {keys.error ? (
        <div className="mt-6">
          <Notice kind="warning">{keys.error.message}</Notice>
        </div>
      ) : null}
    </div>
  )
}

// projectURLOf puts the project's ref in front of the platform's own hosts, which
// the server answers on /_console/config.
export function projectURLOf(projectBase: string | undefined, ref: string) {
  if (!projectBase) return ''
  const base = new URL(projectBase)
  return `${base.protocol}//${ref}.${base.host}`
}
