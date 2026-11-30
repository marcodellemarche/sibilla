// The made-up platform: every route the console calls, answered from memory.
// Writes change the state for this visit only; a reload seeds it again.

import type { AccessToken, AuthConfig, Domain, Project, Site } from '../api.ts'
import { normalHost } from '../domains.ts'
import {
	defaultAuth,
	digestOf,
	keysOf,
	minute,
	noApp,
	platformAddress,
	scramble,
	seed,
	siteHost,
	siteURL,
	startingBackups,
	version,
	type DemoProject,
	type DemoState,
} from './data.ts'

/** Answer is what the platform says to one request: JSON, or plain text for an app's logs. */
export type Answer = { status: number; body?: unknown; text?: string }

// How long a new project or backend takes to come up, and a deleted one to go.
const comingUpFor = 8000
const goingDownFor = 4000
// How long a new custom domain waits for its certificate.
const certificateAfter = 20000
// How long an image deploy is pending before its app is ready.
const appReadyAfter = 6000
const variableName = /^[A-Za-z_][A-Za-z0-9_]{0,255}$/

const domainLimit = 5

function ok(body: unknown): Answer {
	return { status: 200, body }
}

function fail(status: number, message: string): Answer {
	return { status, body: { message } }
}

const noContent: Answer = { status: 204 }

export class DemoPlatform {
	private state: DemoState
	private email: string | null = null
	private readonly now: () => number
	private made = 0
	// When each domain added during the visit gets its certificate. The seeded
	// waiting one is not here: its DNS was never set, so it keeps waiting.
	private readonly certificates = new Map<string, number>()
	// When each pending image deploy goes live, by project ref.
	private readonly appsReady = new Map<string, number>()

	constructor(now: () => number = Date.now) {
		this.now = now
		this.state = seed(now())
	}

	/** handle answers one request: the method, the path with its query, and the JSON body. */
	handle(method: string, address: string, body: unknown): Answer {
		this.settle()
		const path = address.split('?')[0] ?? ''
		const parts = path.split('/').filter((part) => part !== '')
		const route = `${method} /${parts.join('/')}`

		if (route === 'GET /_console/session') return this.email === null ? fail(401, 'not signed in') : ok(this.session())
		if (route === 'POST /_console/sign-in') return this.signIn(body)
		if (route === 'GET /_console/version') return ok({ version, latest: null, release_url: null })
		// Everything below is behind the sign-in, as on a real console.
		if (this.email === null) return fail(401, 'not signed in')
		if (route === 'POST /_console/sign-out') {
			this.email = null
			return noContent
		}

		if (parts[0] === '_console' && parts[1] === 'projects' && parts.length === 4) {
			const found = this.find(parts[2] ?? '')
			if (found === undefined) return fail(404, 'project not found')
			if (method === 'POST' && parts[3] === 'secret-key') return ok({ api_key: found.secretKey })
			if (method === 'POST' && parts[3] === 'studio') {
				const section = (body as { section?: string } | undefined)?.section ?? 'database'
				return ok({ url: `studio/${section}.png` })
			}
		}

		if (parts[0] !== 'api') return fail(404, 'no such route')
		const rest = parts.slice(1)

		if (rest[0] === 'v1') return this.v1(method, rest.slice(1), body)
		if (rest[0] === 'platform') return this.platform(method, rest.slice(1), body, new URLSearchParams(address.split('?')[1] ?? ''))
		return fail(404, 'no such route')
	}

	private session(): { email: string; csrf: string; platform: string } {
		return { email: this.email ?? '', csrf: 'demo', platform: platformAddress }
	}

	private signIn(body: unknown): Answer {
		const { email = '', password = '' } = (body ?? {}) as { email?: string; password?: string }
		if (email.trim() === '' || password === '') return fail(400, 'email and password are required')
		this.email = email.trim()
		return ok(this.session())
	}

	private v1(method: string, parts: string[], body: unknown): Answer {
		if (parts[0] === 'organizations' && parts.length === 1 && method === 'GET') return ok(this.state.organizations)
		if (parts[0] !== 'projects') return fail(404, 'no such route')
		if (parts.length === 1) {
			if (method === 'GET') return ok(this.state.projects.map((one) => one.project))
			if (method === 'POST') return this.createProject(body)
		}
		const found = this.find(parts[1] ?? '')
		if (found === undefined) return fail(404, 'project not found')
		const what = parts.slice(2).join('/')

		if (what === '') {
			if (method === 'GET') return ok(found.project)
			if (method === 'DELETE') return this.deleteProject(found)
		}
		const backendRoute = what === 'api-keys' || what === 'config/auth' || what === 'secrets' || what === 'functions'
		if (backendRoute && !hasBackend(found.project)) return noBackend(found.project)
		if (what === 'api-keys' && method === 'GET') {
			if (!usable(found.project)) return ok([])
			return ok([{ name: 'default', type: 'publishable', api_key: found.publishableKey }])
		}
		if (what === 'config/auth') {
			if (method === 'GET') return ok(found.auth)
			if (method === 'PATCH') return this.patchAuth(found, body)
		}
		if (what === 'secrets') {
			if (method === 'GET') return ok(found.secrets)
			if (method === 'POST') return this.setSecrets(found, body)
			if (method === 'DELETE') {
				const names = Array.isArray(body) ? (body as string[]) : []
				found.secrets = found.secrets.filter((secret) => !names.includes(secret.name))
				return ok({})
			}
		}
		if (what === 'functions' && method === 'GET') return ok(found.functions)
		return fail(404, 'no such route')
	}

	private platform(method: string, parts: string[], body: unknown, query: URLSearchParams): Answer {
		if (parts[0] === 'access-tokens') return this.tokens(method, parts.slice(1), body)
		if (parts[0] !== 'projects') return fail(404, 'no such route')
		const found = this.find(parts[1] ?? '')
		if (found === undefined) return fail(404, 'project not found')
		const what = parts.slice(2)

		if (what[0] === 'backend' && what.length === 1) {
			if (method === 'POST') return this.addBackend(found)
			if (method === 'DELETE') return this.removeBackend(found, body)
		}
		if (what[0] === 'backups' && what.length === 1 && method === 'GET') {
			return hasBackend(found.project) ? ok(found.backups) : noBackend(found.project)
		}
		if (what[0] === 'app' && what.length === 2) return this.app(found, method, what[1] ?? '', query, body)
		if (what[0] !== 'site') return fail(404, 'no such route')
		if (what.length === 1 && method === 'GET') return ok(siteOf(found))
		if (what[1] === 'rollback' && what.length === 2 && method === 'POST') return this.rollback(found, body)
		if (what[1] === 'domains') {
			if (what.length === 2 && method === 'GET') return ok({ domains: found.domains })
			if (what.length === 2 && method === 'POST') return this.addDomain(found, body)
			if (what.length === 3 && method === 'DELETE') {
				const host = decodeURIComponent(what[2] ?? '')
				if (!found.domains.some((domain) => domain.host === host)) return fail(404, `the site has no domain ${host}`)
				found.domains = found.domains.filter((domain) => domain.host !== host)
				this.certificates.delete(host)
				return noContent
			}
		}
		return fail(404, 'no such route')
	}

	private createProject(body: unknown): Answer {
		const { name = '', organization_slug: slug = '', backend = true } = (body ?? {}) as {
			name?: string
			organization_slug?: string
			backend?: boolean
		}
		const trimmed = name.trim()
		if (trimmed === '') return fail(400, 'name is required')
		if (!this.state.organizations.some((one) => one.id === slug)) return fail(404, `organization ${slug} does not exist`)
		this.made++
		const ref = scramble(`${trimmed}-${this.made}`, 20).toLowerCase()
		const keys = keysOf(ref)
		const created: DemoProject = {
			project: { ref, name: trimmed, status: backend ? 'COMING_UP' : 'INACTIVE', organization_slug: slug },
			settlesAt: backend ? this.now() + comingUpFor : null,
			publishableKey: keys.publishable,
			secretKey: keys.secret,
			deploys: [],
			app: noApp(),
			domains: [],
			functions: [],
			secrets: [],
			auth: defaultAuth(ref),
			backups: { enabled: true, reachable: true, status: startingBackups() },
		}
		this.state.projects.push(created)
		return { status: 201, body: created.project }
	}

	// addBackend brings a stack up on the same ref, with keys of its own.
	private addBackend(found: DemoProject): Answer {
		if (found.project.status !== 'INACTIVE') {
			return fail(409, `project ${found.project.name} (${found.project.ref}) is ${found.project.status}: only a project with no backend can get one`)
		}
		this.made++
		const keys = keysOf(`${found.project.ref}-${this.made}`)
		found.publishableKey = keys.publishable
		found.secretKey = keys.secret
		found.backups = { enabled: true, reachable: true, status: startingBackups() }
		found.project = { ...found.project, status: 'COMING_UP' }
		found.settlesAt = this.now() + comingUpFor
		return { status: 202, body: found.project }
	}

	// removeBackend takes the stack down and keeps the site, its domains and its deploys.
	private removeBackend(found: DemoProject, body: unknown): Answer {
		const { name, without_copy: withoutCopy } = (body ?? {}) as { name?: string; without_copy?: boolean }
		if (name !== found.project.name) return fail(400, `name must be the project's name, ${found.project.name}`)
		if (!['ACTIVE_HEALTHY', 'COMING_UP', 'INIT_FAILED'].includes(found.project.status)) {
			return fail(409, `project ${found.project.name} (${found.project.ref}) is ${found.project.status}: its backend cannot be removed`)
		}
		if (!found.backups.enabled && withoutCopy !== true) {
			return fail(409, 'this platform has no backups: removing the backend needs without_copy')
		}
		found.project = { ...found.project, status: 'PAUSING' }
		found.settlesAt = this.now() + goingDownFor
		return { status: 202, body: found.project }
	}

	private deleteProject(found: DemoProject): Answer {
		found.project = { ...found.project, status: 'GOING_DOWN' }
		found.settlesAt = this.now() + goingDownFor
		return noContent
	}

	private patchAuth(found: DemoProject, body: unknown): Answer {
		const change = (body ?? {}) as Record<string, string>
		const next: Record<string, string | null | undefined> = { ...found.auth }
		for (const [field, value] of Object.entries(change)) {
			if (field === 'site_url' || field === 'uri_allow_list') {
				next[field] = value
				continue
			}
			// An empty mail field goes back to the platform's default.
			next[field] = value === '' ? null : value
		}
		found.auth = next as AuthConfig
		return ok(found.auth)
	}

	private setSecrets(found: DemoProject, body: unknown): Answer {
		const given = Array.isArray(body) ? (body as Array<{ name: string; value: string }>) : []
		const at = new Date(this.now()).toISOString()
		for (const { name, value } of given) {
			const secret = { name, value: digestOf(value), updated_at: at }
			const index = found.secrets.findIndex((one) => one.name === name)
			if (index === -1) found.secrets.push(secret)
			else found.secrets[index] = secret
		}
		return ok({})
	}

	// rollback makes a deploy of files live at once; an image goes pending and
	// live once its app is ready, as on the platform.
	private rollback(found: DemoProject, body: unknown): Answer {
		const wanted = (body as { number?: number } | undefined)?.number
		const target = found.deploys.find((one) => one.number === wanted)
		if (target === undefined) return fail(404, `the site has no deploy ${String(wanted)}`)
		if (target.live) return fail(409, `deploy ${target.number} is live already`)
		if (target.state === 'pending') return fail(409, `deploy ${target.number} is going live already`)
		for (const one of found.deploys) {
			if (one.state === 'pending') {
				one.state = 'failed'
				one.reason = `deploy ${target.number} replaced it before it was ready`
			}
		}
		this.appsReady.delete(found.project.ref)
		if (target.kind === 'image') {
			target.state = 'pending'
			target.reason = ''
			this.appsReady.set(found.project.ref, this.now() + appReadyAfter)
			return { status: 202, body: target }
		}
		for (const one of found.deploys) one.live = one === target
		return ok(target)
	}

	private app(found: DemoProject, method: string, what: string, query: URLSearchParams, body: unknown): Answer {
		const app = found.app
		if (what === 'env' && method === 'GET') return ok({ variables: app.variables })
		if (what === 'env' && method === 'PUT') return this.changeVariables(found, body)
		if (what === 'registry') {
			if (method === 'GET') return app.registry === null ? fail(404, 'the project has no pull credentials') : ok(app.registry)
			if (method === 'PUT') {
				const { registry = '', username = '', password = '' } = (body ?? {}) as Record<string, string>
				if (registry === '' || username === '' || password === '') {
					return fail(400, 'pull credentials need "registry", "username" and "password"')
				}
				if (!/^[a-z0-9.-]+(:[0-9]+)?$/.test(registry)) {
					return fail(400, `${registry} is not a registry host, such as ghcr.io or registry.example.com:5000`)
				}
				app.registry = { registry, username, updated_at: new Date(this.now()).toISOString() }
				return ok(app.registry)
			}
			if (method === 'DELETE') {
				if (app.registry === null) return fail(404, 'the project has no pull credentials')
				app.registry = null
				return noContent
			}
		}
		if (what === 'logs' && method === 'GET') {
			const previous = query.get('previous') === 'true'
			if (!runsAnApp(found)) return fail(404, 'the project has no app running')
			const logs = previous ? app.previousLogs : app.logs
			if (logs === null) return fail(404, 'the app has not restarted, so it has no previous run')
			const tail = Number(query.get('tail') ?? '200')
			return { status: 200, text: logs.split('\n').slice(-tail - 1).join('\n') }
		}
		return fail(404, 'no such route')
	}

	private changeVariables(found: DemoProject, body: unknown): Answer {
		const { set = {}, unset = [] } = (body ?? {}) as { set?: Record<string, string>; unset?: string[] }
		const names = [...Object.keys(set), ...unset]
		if (names.length === 0) return fail(400, 'the request names nothing to set and nothing to unset')
		for (const name of names) {
			if (!variableName.test(name)) return fail(400, `${name} is not a variable name: a letter or _, then letters, digits and _`)
			if (name === 'PORT') return fail(400, 'PORT is set by the platform to the port of the deploy')
			if (name in set && unset.includes(name)) return fail(400, `${name} is both set and unset`)
		}
		const at = new Date(this.now()).toISOString()
		const kept = found.app.variables.filter((one) => !names.includes(one.name))
		const added = Object.keys(set).map((name) => ({ name, updated_at: at }))
		found.app.variables = [...kept, ...added].sort((a, b) => a.name.localeCompare(b.name))
		return ok({ variables: found.app.variables })
	}

	private addDomain(found: DemoProject, body: unknown): Answer {
		const host = normalHost((body as { host?: string } | undefined)?.host ?? '')
		if (host === '') return fail(400, 'host is required')
		if (this.state.projects.some((one) => one.domains.some((domain) => domain.host === host))) {
			return fail(409, `${host} is already a domain of a site`)
		}
		if (found.domains.length >= domainLimit) return fail(409, `a site has at most ${domainLimit} domains`)
		const domain: Domain = {
			host,
			url: `https://${host}`,
			state: 'waiting',
			reason: 'the DNS record does not point at the platform yet',
			created_at: new Date(this.now()).toISOString(),
			dns: { type: 'CNAME', name: host, value: siteHost(found.project.ref) },
		}
		found.domains.push(domain)
		this.certificates.set(host, this.now() + certificateAfter)
		return { status: 201, body: domain }
	}

	private tokens(method: string, parts: string[], body: unknown): Answer {
		if (parts.length === 0 && method === 'GET') return ok(this.state.tokens)
		if (parts.length === 0 && method === 'POST') {
			const { name = '', expires_in_hours: hours = 0 } = (body ?? {}) as { name?: string; expires_in_hours?: number }
			if (name.trim() === '') return fail(400, 'name is required')
			const now = this.now()
			const token: AccessToken = {
				id: `d0e5a1f2-0000-4000-8000-${String(this.state.tokens.length + 1).padStart(12, '0')}`,
				name: name.trim(),
				created_at: new Date(now).toISOString(),
				last_used_at: null,
				expires_at: hours > 0 ? new Date(now + hours * 60 * minute).toISOString() : null,
				revoked_at: null,
			}
			this.state.tokens.unshift(token)
			const plaintext = `sbp_${scramble(token.id, 40).toLowerCase().replace(/[^0-9a-f]/g, (char) => (char.charCodeAt(0) % 16).toString(16))}`
			return { status: 201, body: { ...token, access_token: plaintext } }
		}
		if (parts.length === 1 && method === 'DELETE') {
			const token = this.state.tokens.find((one) => one.id === parts[0])
			if (token === undefined) return fail(404, 'access token not found')
			token.revoked_at = new Date(this.now()).toISOString()
			return noContent
		}
		return fail(404, 'no such route')
	}

	private find(ref: string): DemoProject | undefined {
		return this.state.projects.find((one) => one.project.ref === ref && one.project.status !== 'REMOVED')
	}

	// settle moves every project and domain that was waiting on the clock.
	private settle(): void {
		const now = this.now()
		for (const one of this.state.projects) {
			if (one.settlesAt !== null && now >= one.settlesAt) {
				one.settlesAt = null
				const status = { GOING_DOWN: 'REMOVED', PAUSING: 'INACTIVE' }[one.project.status] ?? 'ACTIVE_HEALTHY'
				one.project = { ...one.project, status }
				// What lived in the stack goes with it: the functions and their secrets.
				if (status === 'INACTIVE') {
					one.functions = []
					one.secrets = []
				}
			}
			const ready = this.appsReady.get(one.project.ref)
			if (ready !== undefined && now >= ready) {
				this.appsReady.delete(one.project.ref)
				for (const deploy of one.deploys) {
					deploy.live = deploy.state === 'pending'
					if (deploy.live) deploy.state = 'ready'
				}
			}
			for (const domain of one.domains) {
				const certified = this.certificates.get(domain.host)
				if (domain.state === 'waiting' && certified !== undefined && now >= certified) {
					domain.state = 'ready'
					domain.reason = ''
				}
			}
		}
		this.state.projects = this.state.projects.filter((one) => one.project.status !== 'REMOVED')
	}
}

function usable(project: Project): boolean {
	return project.status === 'ACTIVE_HEALTHY'
}

function hasBackend(project: Project): boolean {
	return project.status !== 'INACTIVE' && project.status !== 'PAUSING'
}

function noBackend(project: Project): Answer {
	return fail(409, `project ${project.name} (${project.ref}) has no backend: add one from the console or with sibilla backend add`)
}

function siteOf(found: DemoProject): Site {
	const live = found.deploys.find((one) => one.live)
	const pending = found.deploys.find((one) => one.state === 'pending')
	return { url: siteURL(found.project.ref), live: live?.number ?? null, pending: pending?.number ?? null, deploys: found.deploys }
}

// runsAnApp says whether an app's container is there to read: an image is live or on its way.
function runsAnApp(found: DemoProject): boolean {
	return found.deploys.some((one) => one.kind === 'image' && (one.live || one.state === 'pending'))
}
