import * as monaco from 'monaco-editor'
import { loader } from '@monaco-editor/react'
import EditorWorker from 'monaco-editor/editor/editor.worker?worker'

// Monaco arrives from a CDN by default (jsdelivr), which the console must not
// contact: it loads nothing from outside its own server. This points the loader
// at the copy in our bundle and at the worker Vite emits beside it.
window.MonacoEnvironment = {
  getWorker: () => new EditorWorker(),
}
loader.config({ monaco })
