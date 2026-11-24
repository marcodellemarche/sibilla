import { useEffect, useState } from 'react'
import { api } from '@/lib/api'
import { Notice } from '@/shell/ui'

// StudioFrame shows the project's stock Studio inside the shell. The hand-off
// happens in the frame: the ticket sets a host-only cookie on the Studio host,
// and only a navigation can carry it there. The page wanted goes with the
// ticket, so the proxy can land Studio's redirect on it.
export function StudioFrame({ ref: projectRef, path }: { ref: string; path: string }) {
  const [ticketURL, setTicketURL] = useState<string | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let live = true
    setTicketURL(null)
    setError('')
    api
      .studioTicket(projectRef)
      .then((answer) => {
        if (!live) return
        const url = new URL(answer.url)
        url.searchParams.set('sibilla_frame', path)
        setTicketURL(url.toString())
      })
      .catch((cause: Error) => {
        if (live) setError(cause.message)
      })
    return () => {
      live = false
    }
  }, [projectRef, path])

  if (error) {
    return <Notice kind="danger">Studio could not be opened: {error}</Notice>
  }
  if (!ticketURL) {
    return <p className="text-[var(--sib-muted)]">Opening Studio...</p>
  }
  return (
    <iframe
      key={ticketURL}
      src={ticketURL}
      title="Studio"
      className="min-h-[600px] w-full flex-1 rounded-[var(--sib-radius)] border bg-[var(--sib-surface)]"
      data-testid="studio-frame"
    />
  )
}
