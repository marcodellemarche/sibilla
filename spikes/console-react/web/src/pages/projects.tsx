import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { api, type Project } from '@/lib/api'
import { Notice, PageHeader, Status } from '@/shell/ui'

export function ProjectsPage() {
  const { data, isPending, error } = useQuery({ queryKey: ['projects'], queryFn: api.projects })

  return (
    <div>
      <PageHeader title="Projects" />
      {error ? <Notice kind="danger">{error.message}</Notice> : null}
      {isPending ? <p className="text-[var(--sib-muted)]">Loading...</p> : null}
      {data && data.length === 0 ? (
        <Notice kind="info">This account has no projects yet.</Notice>
      ) : null}
      {data && data.length > 0 ? (
        <div className="overflow-x-auto">
        <table className="w-full min-w-[36rem] border-collapse bg-[var(--sib-surface)] text-[var(--sib-text-sm)]">
          <thead>
            <tr className="border-b text-left">
              <th className="px-3 py-2 font-semibold">Name</th>
              <th className="px-3 py-2 font-semibold">Ref</th>
              <th className="px-3 py-2 font-semibold">Status</th>
              <th className="px-3 py-2 font-semibold">Created</th>
            </tr>
          </thead>
          <tbody>
            {data.map((project) => (
              <ProjectRow key={project.ref} project={project} />
            ))}
          </tbody>
        </table>
        </div>
      ) : null}
    </div>
  )
}

function ProjectRow({ project }: { project: Project }) {
  return (
    <tr className="border-b last:border-b-0 hover:bg-[var(--sib-raised)]">
      <td className="px-3 py-2">
        <Link to={`/projects/${project.ref}`} className="text-[var(--sib-link)] hover:underline">
          {project.name}
        </Link>
      </td>
      <td className="px-3 py-2 mono text-[var(--sib-muted)]">{project.ref}</td>
      <td className="px-3 py-2">
        <Status status={project.status} />
      </td>
      <td className="px-3 py-2 text-[var(--sib-muted)]">
        {new Date(project.created_at).toLocaleString()}
      </td>
    </tr>
  )
}
