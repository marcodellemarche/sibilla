import { useEffect, useState, type ComponentType } from 'react'

// The copied SQL editor mounts this instead of @monaco-editor/react directly, so
// Monaco is a chunk of its own: it is 1.4 MB compressed and only the two
// Platform Kit sections that run SQL need it.
export function MonacoEditor(props: Record<string, unknown>) {
  const [Editor, setEditor] = useState<ComponentType<Record<string, unknown>> | null>(null)

  useEffect(() => {
    let live = true
    // The config first: it points the loader at our own copy of Monaco.
    Promise.all([import('@/lib/monaco'), import('@monaco-editor/react')]).then(([, module]) => {
      if (live) setEditor(() => module.Editor as ComponentType<Record<string, unknown>>)
    })
    return () => {
      live = false
    }
  }, [])

  if (!Editor) {
    return <div style={{ height: (props.height as string) ?? '200px' }} />
  }
  return <Editor {...props} />
}
