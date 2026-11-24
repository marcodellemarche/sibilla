# Platform Kit, copied

The React components of Supabase's Platform Kit, plus the shadcn/ui components they import, copied into this spike so it builds on its own. Nothing here is installed from a package.

## Source

| What | Where |
|---|---|
| Platform Kit registry | `https://supabase.com/library/r/platform-kit-nextjs.json` |
| SHA-256 of that file, read on 2026-11-24 | `ea7182ec84e70dbb4c419bf4bd53eb4ad577d0303d71677c0a6156b0a7b072b1` |
| Licence of the source | Apache-2.0, `https://github.com/supabase/supabase` (the `platform-kit-nextjs` folder) |
| Last commit on that folder when the brief was written | 2026-07-20 |
| shadcn/ui style | `default`, from `https://ui.shadcn.com/r/styles/default/<name>.json`, read on 2026-11-24 |

The registry file holds 32 files under `files[].content`. What is copied here is what the four sections the spike uses import, plus the shadcn/ui components they need. The import paths stay the ones upstream uses: `@/registry/default/...` is mapped to this folder by `vite.config.ts` and `tsconfig.app.json`, so the files below are the upstream text and a diff against the registry means something.

## What was not copied

- `components/logo-supabase.tsx` and every use of it: the Supabase logo is theirs and this product must not carry it.
- `app/api/ai/sql/route.ts` and `components/supabase-manager/suggestions.tsx`, with `hooks/use-suggestions.ts`: the AI helper is out of scope.
- `app/api/supabase-proxy/[...path]/route.ts`: the proxy is `server/` instead, a Go program that keeps the access token on the server.
- `components/supabase-manager/index.tsx`: the dialog that holds all the sections. The spike puts the sections in pages of its own, so the dialog is not used. `contexts/SheetNavigationContext.tsx`, which the dialog sets up, is copied because the database section needs it.
- `components/supabase-manager/logs.tsx`, `storage.tsx` with `hooks/use-logs.ts`, `hooks/use-storage.ts` and `lib/logs.ts`: the logs and the storage listing need routes this platform does not have, and Studio covers both.

## Every file changed, and why

| File | Change | Why |
|---|---|---|
| `lib/management-api.ts` | the base URL is `/api`, not `/api/supabase-proxy`, and a `client.use()` middleware adds `X-Sibilla-CSRF` to every write | the proxy is ours, and it refuses a write with no forgery token |
| `components/supabase-manager/secrets.tsx` | the hidden "Remove" label is `Label`, not `FormLabel` | `FormLabel` throws outside a `FormField`, and that one sits outside: the secrets section crashed the page with `useFormField should be used within <FormField>` |
| `components/sql-editor.tsx` | `Editor` comes from `@/shell/monaco-editor`, and `onChange` is typed | Monaco is 1.4 MB compressed and is loaded as its own chunk, only when a section that runs SQL appears; the type is what the wrapper needs |
| `components/users-growth-chart.tsx` | the unused `import * as React` is gone | it was unused and the build refuses unused locals |
| `hooks/use-auth.ts`, `hooks/use-secrets.ts` | `onSuccess: (data, …)` is `onSuccess: (_data, …)` | the parameter was unused, same reason |
| `src/components/ui/switch.tsx` | takes a `size` prop (`sm` or `default`) | the SQL editor passes `size="sm"` and the shadcn `switch` of today does not take one |

Everything else under `src/platform-kit/` and `src/components/ui/` is the upstream text, byte for byte, with only the import paths rewritten.

## The one thing upstream expects that this spike does not do

Platform Kit is written for Next.js. The spike removes the two places that needed it: the `next/link` footer link to the Supabase dashboard (it was inside the dialog, which is not copied) and the two server routes. What is left is plain React and runs under Vite unchanged.

`sql-editor.tsx` still reads `process.env.NEXT_PUBLIC_ENABLE_AI_QUERIES`. `vite.config.ts` defines it as `"false"`, which is the value a build without the AI route wants.
