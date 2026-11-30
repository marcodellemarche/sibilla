// The console's own JSON routes, and the platform API behind them. Every call
// carries the forgery token a write needs, and a 401 means the session is over.

/** apiError is an answer that is not what was asked for, with the API's message. */
export class ApiError extends Error {
	readonly status: number

	constructor(status: number, message: string) {
		super(message)
		this.name = 'ApiError'
		this.status = status
	}
}

/** session is who is signed in, the token a write carries and where the platform is. */
export type Session = { email: string; csrf: string; platform: string }

/** A listener of the one event that ends every page: the session. */
type ExpiredListener = () => void
const expiredListeners = new Set<ExpiredListener>()

/** onExpired registers what runs when a 401 ends the session. */
export function onExpired(listener: ExpiredListener): () => void {
	expiredListeners.add(listener)
	return () => expiredListeners.delete(listener)
}

const REQUEST_TIMEOUT = 60000

let csrf = ''

/** setCSRF keeps the token every write carries. */
export function setCSRF(token: string): void {
	csrf = token
}

async function readError(response: Response): Promise<ApiError> {
	let message = ''
	try {
		const body = (await response.json()) as { message?: string }
		message = body.message ?? ''
	} catch {
		message = ''
	}
	if (message === '') message = `the console answered ${response.status}`
	return new ApiError(response.status, message)
}

/** request is one call to the console, with the token and the cookies it needs. */
async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
	const response = await send(method, path, body)
	if (response.status === 204) return undefined as T
	return (await response.json()) as T
}

/** requestText is a call whose answer is plain text: an app's logs. */
async function requestText(path: string): Promise<string> {
	return await (await send('GET', path)).text()
}

async function send(method: string, path: string, body?: unknown): Promise<Response> {
	const headers: Record<string, string> = { Accept: 'application/json' }
	if (body !== undefined) headers['Content-Type'] = 'application/json'
	if (method !== 'GET' && csrf !== '') headers['X-Sibilla-CSRF'] = csrf
	const response = await fetch(path, {
		method,
		headers,
		credentials: 'same-origin',
		// Longer than the console waits for the API, so its own answer comes first.
		signal: AbortSignal.timeout(REQUEST_TIMEOUT),
		...(body === undefined ? {} : { body: JSON.stringify(body) }),
	})
	if (response.status === 401) {
		for (const listener of expiredListeners) listener()
	}
	if (!response.ok) throw await readError(response)
	return response
}

// --- the console's own routes -----------------------------------------------------

/** getSession answers who is signed in, or 401 when nobody is. */
export async function getSession(): Promise<Session> {
	const session = await request<Session>('GET', '/_console/session')
	setCSRF(session.csrf)
	return session
}

/** signIn asks the platform for a session through the console. */
export async function signIn(email: string, password: string): Promise<Session> {
	const session = await request<Session>('POST', '/_console/sign-in', { email, password })
	setCSRF(session.csrf)
	return session
}

/** signOut revokes the session's token and forgets the session. */
export async function signOut(): Promise<void> {
	await request<void>('POST', '/_console/sign-out')
	csrf = ''
}

/** forgetCSRF drops the token, for a session that has ended. */
export function forgetCSRF(): void {
	csrf = ''
}

// --- the platform API -------------------------------------------------------------

/** project is one element of GET /v1/projects, with the fields the pages show. */
export type Project = {
	ref: string
	name: string
	status: string
	organization_slug: string
}

/** organization is one element of GET /v1/organizations. */
export type Organization = { id: string; name: string }

/** key is one element of GET /v1/projects/{ref}/api-keys, secret keys removed. */
type Key = { name: string; type: string; api_key: string | null }

/** deploy is one element of the site's answer: a folder of files, or an image that runs as the app. */
export type Deploy = {
	number: number
	created_at: string
	created_by: string | null
	files: number
	bytes: number
	live: boolean
	kind: 'files' | 'image'
	image: string | null
	digest: string | null
	port: number | null
	memory_mib: number | null
	state: 'pending' | 'ready' | 'failed'
	reason: string
}

/** site is the answer of GET /platform/projects/{ref}/site; pending is the image deploy on its way to live. */
export type Site = { url: string; live: number | null; pending: number | null; deploys: Deploy[] }

/** AppVariable is one of an app's variables: its name and when it was set, never its value. */
export type AppVariable = { name: string; updated_at: string }

/** AppRegistry is a project's pull credentials: the registry and the user, never the password. */
export type AppRegistry = { registry: string; username: string; updated_at: string }

/** domain is one custom domain of a site, with its certificate's state and the DNS record to set. */
export type Domain = {
	host: string
	url: string
	state: 'waiting' | 'ready' | 'failed'
	reason: string
	created_at: string
	dns: { type: string; name: string; value: string }
}

/** Backups is GET /platform/projects/{ref}/backups: the sidecar's report. */
export type Backups = {
	enabled: boolean
	reachable: boolean
	problem?: string
	status?: {
		state: string
		problems: string[] | null
		window_from: string | null
		window_to: string | null
		wal: { closed_at: string | null; spooled: number }
		base_backups: { newest_at: string | null; newest_key?: string }
	}
	/** files is the Storage files' sidecar, absent from an API older than it. */
	files?: {
		reachable: boolean
		problem?: string
		status?: { state: string; problems: string[] | null; manifest_at: string | null; files: number; last_error?: string }
	}
}

/** MailKind names one of the auth mails a project may word as its own. */
export type MailKind = 'magic_link' | 'confirmation' | 'recovery' | 'invite' | 'email_change'

/** AuthConfig is the part of the answer the console reads; a mail field is null when the project uses the platform's default. */
export type AuthConfig = {
	site_url: string
	uri_allow_list: string
	smtp_admin_email?: string | null
	smtp_sender_name?: string | null
} & { [K in MailKind as `mailer_subjects_${K}` | `mailer_templates_${K}_content`]?: string | null }

/** AuthConfigChange is a PATCH body: the fields to write, an empty string clearing a mail field. */
export type AuthConfigChange = Partial<Record<keyof AuthConfig, string>>

/** secret is one element of GET /v1/projects/{ref}/secrets: the digest, never the value. */
export type Secret = { name: string; value: string; updated_at?: string }

/** accessToken is one element of GET /platform/access-tokens. It never holds the token itself. */
export type AccessToken = {
	id: string
	name: string
	created_at: string
	last_used_at: string | null
	expires_at: string | null
	revoked_at: string | null
}

/** EdgeFunction is one element of GET /v1/projects/{ref}/functions; the times are milliseconds. */
export type EdgeFunction = {
	slug: string
	name: string
	status: string
	version: number
	created_at: number
	updated_at: number
	verify_jwt?: boolean
}

/** ConsoleVersion is GET /_console/version: the platform's version and the newest release, when it is known. */
export type ConsoleVersion = { version: string; latest: string | null; release_url: string | null }

/** createdToken is the one answer a token's plaintext is ever in. */
export type CreatedToken = AccessToken & { access_token: string }

export const organizations = (): Promise<Organization[]> => request('GET', '/api/v1/organizations')

export const projects = (): Promise<Project[]> => request('GET', '/api/v1/projects')

export const project = (ref: string): Promise<Project> => request('GET', `/api/v1/projects/${ref}`)

/** createProject sends `backend` only to ask for none: the official body has no such field. */
export const createProject = (organizationSlug: string, name: string, backend: boolean): Promise<Project> =>
	request('POST', '/api/v1/projects', { organization_slug: organizationSlug, name, ...(backend ? {} : { backend: false }) })

/** addBackend asks for a backend for a project that has none; it answers the project coming up. */
export const addBackend = (ref: string): Promise<Project> => request('POST', `/api/platform/projects/${ref}/backend`)

/** removeBackend takes the project's name typed back, and without backups the choice to keep no copy. */
export const removeBackend = (ref: string, name: string, withoutCopy: boolean): Promise<Project> =>
	request('DELETE', `/api/platform/projects/${ref}/backend`, { name, ...(withoutCopy ? { without_copy: true } : {}) })

export const deleteProject = (ref: string): Promise<void> => request('DELETE', `/api/v1/projects/${ref}`)

export const projectKeys = (ref: string): Promise<Key[]> => request('GET', `/api/v1/projects/${ref}/api-keys?reveal=true`)

/** secretKey asks for one project's secret key: the only answer it is ever in. */
export const secretKey = (ref: string): Promise<string> =>
	request<{ api_key: string }>('POST', `/_console/projects/${ref}/secret-key`).then((answer) => answer.api_key)

export const authConfig = (ref: string): Promise<AuthConfig> => request('GET', `/api/v1/projects/${ref}/config/auth`)

/** patchAuthConfig writes the fields it is given and answers what GET would. */
export const patchAuthConfig = (ref: string, body: AuthConfigChange): Promise<AuthConfig> =>
	request('PATCH', `/api/v1/projects/${ref}/config/auth`, body)

export const secrets = (ref: string): Promise<Secret[]> => request('GET', `/api/v1/projects/${ref}/secrets`)

export const setSecret = (ref: string, name: string, value: string): Promise<void> =>
	request('POST', `/api/v1/projects/${ref}/secrets`, [{ name, value }])

export const deleteSecret = (ref: string, name: string): Promise<void> =>
	request('DELETE', `/api/v1/projects/${ref}/secrets`, [name])

export const projectFunctions = (ref: string): Promise<EdgeFunction[]> => request('GET', `/api/v1/projects/${ref}/functions`)

export const consoleVersion = (): Promise<ConsoleVersion> => request('GET', '/_console/version')

export const projectSite = (ref: string): Promise<Site> => request('GET', `/api/platform/projects/${ref}/site`)
export const projectBackups = (ref: string): Promise<Backups> => request('GET', `/api/platform/projects/${ref}/backups`)

export const siteDomains = (ref: string): Promise<Domain[]> =>
	request<{ domains: Domain[] }>('GET', `/api/platform/projects/${ref}/site/domains`).then((answer) => answer.domains)

export const addSiteDomain = (ref: string, host: string): Promise<Domain> =>
	request('POST', `/api/platform/projects/${ref}/site/domains`, { host })

export const removeSiteDomain = (ref: string, host: string): Promise<void> =>
	request('DELETE', `/api/platform/projects/${ref}/site/domains/${host}`)

/** studioAddress is the address a section's frame loads: one ticket, once. */
export const studioAddress = (ref: string, section: string): Promise<string> =>
	request<{ url: string }>('POST', `/_console/projects/${ref}/studio`, { section }).then((answer) => answer.url)

/** rollbackSite makes a deploy live. It is called once and never retried. */
export const rollbackSite = (ref: string, number: number): Promise<Deploy> =>
	request('POST', `/api/platform/projects/${ref}/site/rollback`, { number })

export const appVariables = (ref: string): Promise<AppVariable[]> =>
	request<{ variables: AppVariable[] }>('GET', `/api/platform/projects/${ref}/app/env`).then((answer) => answer.variables)

/** changeAppVariables sets and removes variables in one change; the app restarts with them. */
export const changeAppVariables = (ref: string, set: Record<string, string>, unset: string[]): Promise<AppVariable[]> =>
	request<{ variables: AppVariable[] }>('PUT', `/api/platform/projects/${ref}/app/env`, { set, unset }).then(
		(answer) => answer.variables,
	)

/** appRegistry answers the pull credentials, or null when the project has none. */
export async function appRegistry(ref: string): Promise<AppRegistry | null> {
	try {
		return await request<AppRegistry>('GET', `/api/platform/projects/${ref}/app/registry`)
	} catch (failure) {
		if (failure instanceof ApiError && failure.status === 404) return null
		throw failure
	}
}

export const setAppRegistry = (ref: string, registry: string, username: string, password: string): Promise<AppRegistry> =>
	request('PUT', `/api/platform/projects/${ref}/app/registry`, { registry, username, password })

export const clearAppRegistry = (ref: string): Promise<void> => request('DELETE', `/api/platform/projects/${ref}/app/registry`)

/** appLogs is the last lines of the app's container, or of its run before the last restart. */
export const appLogs = (ref: string, previous: boolean): Promise<string> =>
	requestText(`/api/platform/projects/${ref}/app/logs?tail=${appLogLines}&previous=${previous}`)

/** appLogLines is how many lines of the app's logs a page shows. */
export const appLogLines = 200

export const accessTokens = (): Promise<AccessToken[]> => request('GET', '/api/platform/access-tokens')

/** createAccessToken answers the new token's plaintext, the only time it exists. */
export const createAccessToken = (name: string, expiresInHours: number): Promise<CreatedToken> =>
	request('POST', '/api/platform/access-tokens', { name, expires_in_hours: expiresInHours })

export const revokeAccessToken = (id: string): Promise<void> =>
	request('DELETE', `/api/platform/access-tokens/${id}`)

/** publishableKey is the key an app is configured with, when the project has one. */
export function publishableKey(keys: Key[]): string | null {
	const found = keys.find((key) => key.type === 'publishable' && key.api_key !== null)
	return found?.api_key ?? null
}
