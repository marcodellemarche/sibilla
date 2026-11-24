// The one place the console talks to its own server, which adds the access
// token: nothing here ever sees one. Every write carries the forgery token.

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

let csrf = ''

export function setCSRF(token: string) {
  csrf = token
}

export function csrfToken() {
  return csrf
}

type Options = {
  method?: string
  body?: unknown
}

async function request<T>(path: string, options: Options = {}): Promise<T> {
  const method = options.method ?? 'GET'
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (options.body !== undefined) headers['Content-Type'] = 'application/json'
  if (method !== 'GET' && method !== 'HEAD') headers['X-Sibilla-CSRF'] = csrf

  const answer = await fetch(path, {
    method,
    headers,
    credentials: 'same-origin',
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
  })

  const text = await answer.text()
  const parsed = text ? safeJSON(text) : null
  if (!answer.ok) {
    const message =
      parsed && typeof parsed === 'object' && 'message' in parsed
        ? String((parsed as { message: unknown }).message)
        : `${answer.status} ${answer.statusText}`
    throw new ApiError(answer.status, message)
  }
  return parsed as T
}

function safeJSON(text: string): unknown {
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

// The API shapes the pages read, as much of them as the spike uses.

export type Project = {
  id: string
  ref: string
  name: string
  organization_id: string
  organization_slug: string
  region: string
  created_at: string
  status: string
  database?: { host?: string; version?: string; postgres_engine?: string }
}

export type APIKey = {
  name: string
  api_key: string | null
  id: string
  type: string
  prefix: string | null
}

export type AuthConfig = {
  site_url: string
  uri_allow_list: string
  [field: string]: unknown
}

export type Secret = {
  name: string
  value: string
  updated_at?: string
}

export type Session = { email: string; csrf: string }

export const api = {
  session: () => request<Session>('/_console/session'),
  signIn: (email: string, password: string) =>
    request<Session>('/api/platform/sign-in', { method: 'POST', body: { email, password } }),
  signOut: () => request<void>('/_console/sign-out', { method: 'POST' }),

  organizations: () => request<{ id: string; name: string }[]>('/api/v1/organizations'),
  projects: () => request<Project[]>('/api/v1/projects'),
  project: (ref: string) => request<Project>(`/api/v1/projects/${ref}`),
  config: () => request<{ projectBase: string }>('/_console/config'),
  // reveal=true is the only way to get the publishable key, and the answer also
  // carries the secret key: the server strips that one before it reaches us.
  apiKeys: (ref: string) => request<APIKey[]>(`/api/v1/projects/${ref}/api-keys?reveal=true`),

  authConfig: (ref: string) => request<AuthConfig>(`/api/v1/projects/${ref}/config/auth`),
  updateAuthConfig: (ref: string, body: Record<string, unknown>) =>
    request<AuthConfig>(`/api/v1/projects/${ref}/config/auth`, { method: 'PATCH', body }),

  secrets: (ref: string) => request<Secret[]>(`/api/v1/projects/${ref}/secrets`),
  setSecrets: (ref: string, secrets: { name: string; value: string }[]) =>
    request<unknown>(`/api/v1/projects/${ref}/secrets`, { method: 'POST', body: secrets }),
  deleteSecrets: (ref: string, names: string[]) =>
    request<unknown>(`/api/v1/projects/${ref}/secrets`, { method: 'DELETE', body: names }),

  studioTicket: (ref: string) =>
    request<{ ticket: string; url: string }>(`/api/platform/projects/${ref}/studio-ticket`, {
      method: 'POST',
    }),
}
