// The made-up platform the tour starts from: one organization and five projects,
// each in a state a real platform passes through. Every name, address and key is
// invented, and every time is counted back from the moment the page opened.

import type {
	AccessToken,
	AppRegistry,
	AppVariable,
	AuthConfig,
	Backups,
	Deploy,
	Domain,
	EdgeFunction,
	Organization,
	Project,
	Secret,
} from '../api.ts'

/** The platform's own address, which the sign-in answers and every project URL is built on. */
export const platformAddress = 'https://sibilla.example.com'
const projectDomain = 'sibilla.example.com'

export const version = '1.1.0'

/** DemoProject is a project and everything the console reads about it. */
export type DemoProject = {
	project: Project
	/** When a project that is coming up or going down reaches its next state, in ms since the epoch. */
	settlesAt: number | null
	publishableKey: string
	secretKey: string
	deploys: Deploy[]
	domains: Domain[]
	functions: EdgeFunction[]
	secrets: Secret[]
	auth: AuthConfig
	backups: Backups
	app: DemoApp
}

/** DemoApp is what the console reads of a project's app: names and lines, never a value. */
export type DemoApp = {
	variables: AppVariable[]
	registry: AppRegistry | null
	logs: string
	/** The run before the last restart, or null when the app never restarted. */
	previousLogs: string | null
}

/** noApp is the app of a project that never deployed an image. */
export function noApp(): DemoApp {
	return { variables: [], registry: null, logs: '', previousLogs: null }
}

export type DemoState = {
	organizations: Organization[]
	projects: DemoProject[]
	tokens: AccessToken[]
}

const organization: Organization = { id: 'lantern-works', name: 'Lantern Works' }

export const minute = 60 * 1000
export const hour = 60 * minute
export const day = 24 * hour

/** siteURL is where a project's site answers before any custom domain. */
export function siteURL(ref: string): string {
	return `https://${ref}.site.${projectDomain}`
}

/** siteHost is the name a custom domain's CNAME points at. */
export function siteHost(ref: string): string {
	return `${ref}.site.${projectDomain}`
}

/** projectAddress is the project's API address, the one supabase-js is configured with. */
export function projectAddress(ref: string): string {
	return `https://${ref}.${projectDomain}`
}

/** keysOf draws a project's two keys from its ref, so they are the same on every visit. */
export function keysOf(ref: string): { publishable: string; secret: string } {
	return { publishable: `sb_publishable_${scramble(ref, 31)}`, secret: `sb_secret_${scramble(ref, 32)}` }
}

/** digestOf is a stand-in for the SHA-256 the API answers in place of a secret's value. */
export function digestOf(value: string): string {
	let out = ''
	for (let round = 0; out.length < 64; round++) {
		let hash = 2166136261 ^ round
		for (const char of value) hash = Math.imul(hash ^ char.charCodeAt(0), 16777619)
		out += (hash >>> 0).toString(16).padStart(8, '0')
	}
	return out.slice(0, 64)
}

/** scramble turns a seed into a fixed run of letters and digits of the given length. */
export function scramble(seed: string, length: number): string {
	const alphabet = 'abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ'
	let state = 7
	for (const char of seed) state = (Math.imul(state, 31) + char.charCodeAt(0)) >>> 0
	let out = ''
	for (let i = 0; i < length; i++) {
		state = (Math.imul(state, 1103515245) + 12345) >>> 0
		out += alphabet[(state >>> 8) % alphabet.length]
	}
	return out
}

/** defaultAuth is a project's sign-in settings before anyone changed them. */
export function defaultAuth(ref: string): AuthConfig {
	return {
		site_url: siteURL(ref),
		uri_allow_list: '',
		smtp_admin_email: null,
		smtp_sender_name: null,
	}
}

function okBackups(now: number, since: number, key: string): Backups {
	return {
		enabled: true,
		reachable: true,
		status: {
			state: 'ok',
			problems: null,
			window_from: new Date(now - since).toISOString(),
			window_to: new Date(now - 2 * minute).toISOString(),
			wal: { closed_at: new Date(now - 2 * minute).toISOString(), spooled: 0 },
			base_backups: { newest_at: new Date(now - 9 * hour).toISOString(), newest_key: key },
		},
	}
}

/** startingBackups is the report of a backend that has just come up. */
export function startingBackups(): NonNullable<Backups['status']> {
	return { state: 'starting', problems: null, window_from: null, window_to: null, wal: { closed_at: null, spooled: 0 }, base_backups: { newest_at: null } }
}

function deploy(now: number, number: number, ago: number, by: string | null, files: number, bytes: number): Deploy {
	return {
		number,
		created_at: new Date(now - ago).toISOString(),
		created_by: by,
		files,
		bytes,
		live: false,
		kind: 'files',
		image: null,
		digest: null,
		port: null,
		memory_mib: null,
		state: 'ready',
		reason: '',
	}
}

function imageDeploy(now: number, number: number, ago: number, by: string, image: string, state: Deploy['state'], reason = ''): Deploy {
	return {
		...deploy(now, number, ago, by, 0, 0),
		kind: 'image',
		image,
		digest: `sha256:${digestOf(`${image}-${number}`)}`,
		port: 3000,
		memory_mib: 512,
		state,
		reason,
	}
}

/** logLines is what an app wrote, one line a few seconds apart, ending now. */
function logLines(now: number, lines: string[]): string {
	return lines.map((line, index) => `${new Date(now - (lines.length - index) * 7000).toISOString()} ${line}`).join('\n') + '\n'
}

function fn(now: number, slug: string, version: number, createdAgo: number, updatedAgo: number, verifyJWT: boolean): EdgeFunction {
	return {
		slug,
		name: slug,
		status: 'ACTIVE',
		version,
		created_at: now - createdAgo,
		updated_at: now - updatedAgo,
		verify_jwt: verifyJWT,
	}
}

const backupKey = '6F1C2A9E4B7D3058A1E2C4F6B8D0E2F4A6C8D0E2'

/** seed is the platform as the tour opens it, with every time counted back from now. */
export function seed(now: number): DemoState {
	const tidepool = 'tdpqlmxwvrkhzncbaysf'
	const ledger = 'lgdrkwzpvhqmtnxcbfse'
	const postcard = 'pstcrdvnhqmwzlkxbyje'
	const fieldnotes = 'fldntsqzkvmwhrxpbcya'
	const flyer = 'flyersqkmwzvhxbcnpta'

	const tidepoolDeploys = [
		deploy(now, 7, 40 * minute, 'mara@example.com', 214, 3_912_448),
		deploy(now, 6, 26 * hour, 'deploy-bot@example.com', 212, 3_884_102),
		deploy(now, 5, 3 * day, 'mara@example.com', 209, 3_801_337),
		deploy(now, 4, 6 * day, 'jonas@example.com', 198, 3_455_870),
		deploy(now, 3, 9 * day, 'jonas@example.com', 187, 3_120_994),
		deploy(now, 2, 13 * day, 'mara@example.com', 160, 2_650_511),
		deploy(now, 1, 15 * day, 'mara@example.com', 41, 512_330),
	]
	// Deploy 7 went out and was rolled back: 6 is the live one.
	const live = tidepoolDeploys.find((one) => one.number === 6)
	if (live !== undefined) live.live = true

	// postcard is an app: a Next.js server in an image, after two deploys of files.
	const postcardImage = 'ghcr.io/lantern-works/postcard'
	const postcardDeploys = [
		imageDeploy(
			now,
			5,
			50 * minute,
			'deploy-bot@example.com',
			`${postcardImage}:1.3.0`,
			'failed',
			'the app keeps crashing (exit code 1); its last lines:\n' +
				'   ▲ Next.js 15.5.2\n' +
				'   - Local:        http://localhost:3000\n' +
				' ✓ Starting...\n' +
				'Error: RESEND_API_KEY is not set\n' +
				'    at loadConfig (/app/.next/server/chunks/412.js:1:2203)',
		),
		imageDeploy(now, 4, 5 * hour, 'deploy-bot@example.com', `${postcardImage}:1.2.1`, 'ready'),
		imageDeploy(
			now,
			3,
			26 * hour,
			'jonas@example.com',
			`${postcardImage}:1.2.0`,
			'failed',
			'the image could not be pulled: ghcr.io/lantern-works/postcard:1.2.0: denied',
		),
		deploy(now, 2, 2 * day, 'jonas@example.com', 12, 184_220),
		deploy(now, 1, 3 * day, 'jonas@example.com', 11, 179_006),
	]
	const postcardLive = postcardDeploys[1]
	if (postcardLive !== undefined) postcardLive.live = true
	const postcardApp: DemoApp = {
		variables: [
			{ name: 'DATABASE_URL', updated_at: new Date(now - 2 * day).toISOString() },
			{ name: 'NEXT_PUBLIC_SITE_URL', updated_at: new Date(now - 2 * day).toISOString() },
			{ name: 'STRIPE_SECRET', updated_at: new Date(now - 6 * hour).toISOString() },
		],
		registry: { registry: 'ghcr.io', username: 'lantern-deploy', updated_at: new Date(now - 25 * hour).toISOString() },
		logs: logLines(now, [
			'   ▲ Next.js 15.5.2',
			'   - Local:        http://localhost:3000',
			'   - Network:      http://0.0.0.0:3000',
			' ✓ Starting...',
			' ✓ Ready in 412ms',
			'GET / 200 in 38ms',
			'GET /cards/harbor-at-dawn 200 in 61ms',
			'POST /api/send 202 in 140ms',
			'GET /cards/new 200 in 22ms',
		]),
		previousLogs: logLines(now - 5 * hour, [
			'   ▲ Next.js 15.5.2',
			' ✓ Starting...',
			' ✓ Ready in 398ms',
			'GET / 200 in 41ms',
			'<--- Last few GCs --->',
			'FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory',
		]),
	}

	const flyerDeploys = [
		deploy(now, 3, 3 * hour, 'mara@example.com', 9, 96_410),
		deploy(now, 2, 4 * day, 'mara@example.com', 9, 95_877),
		deploy(now, 1, 8 * day, 'mara@example.com', 6, 61_204),
	]
	const flyerLive = flyerDeploys[0]
	if (flyerLive !== undefined) flyerLive.live = true

	const tidepoolKeys = keysOf(tidepool)
	const ledgerKeys = keysOf(ledger)
	const postcardKeys = keysOf(postcard)
	const fieldnotesKeys = keysOf(fieldnotes)
	const flyerKeys = keysOf(flyer)

	return {
		organizations: [organization],
		projects: [
			{
				project: { ref: tidepool, name: 'tidepool', status: 'ACTIVE_HEALTHY', organization_slug: organization.id },
				settlesAt: null,
				publishableKey: tidepoolKeys.publishable,
				secretKey: tidepoolKeys.secret,
				deploys: tidepoolDeploys,
				app: noApp(),
				domains: [
					{
						host: 'tidepool.example.com',
						url: 'https://tidepool.example.com',
						state: 'ready',
						reason: '',
						created_at: new Date(now - 12 * day).toISOString(),
						dns: { type: 'CNAME', name: 'tidepool.example.com', value: siteHost(tidepool) },
					},
					{
						host: 'www.tidepool.example.com',
						url: 'https://www.tidepool.example.com',
						state: 'waiting',
						reason: 'the DNS record does not point at the platform yet',
						created_at: new Date(now - 20 * minute).toISOString(),
						dns: { type: 'CNAME', name: 'www.tidepool.example.com', value: siteHost(tidepool) },
					},
				],
				functions: [
					fn(now, 'send-reminder', 4, 11 * day, 2 * day, true),
					fn(now, 'stripe-webhook', 2, 9 * day, 9 * day, false),
					fn(now, 'resize-photo', 7, 14 * day, 3 * hour, true),
				],
				secrets: [
					{ name: 'STRIPE_SECRET', value: digestOf('tidepool-stripe'), updated_at: new Date(now - 9 * day).toISOString() },
					{ name: 'REMINDER_FROM', value: digestOf('tidepool-from'), updated_at: new Date(now - 11 * day).toISOString() },
				],
				auth: {
					site_url: 'https://tidepool.example.com',
					uri_allow_list: 'https://tidepool.example.com/**,https://www.tidepool.example.com/**,http://localhost:5173/**',
					smtp_admin_email: 'hello@tidepool.example.com',
					smtp_sender_name: 'Tidepool',
					mailer_subjects_magic_link: 'Your Tidepool sign-in link',
					mailer_templates_magic_link_content:
						'<h2>Sign in to Tidepool</h2>\n' +
						'<p>Tap the link to sign in as {{ .Email }}.</p>\n' +
						'<p><a href="{{ .ConfirmationURL }}">Sign in</a></p>\n' +
						'<p><small>The link works once and for one hour.</small></p>\n',
					mailer_subjects_confirmation: 'Confirm your Tidepool account',
					mailer_templates_confirmation_content: null,
				},
				backups: okBackups(now, 14 * day, backupKey),
			},
			{
				project: { ref: ledger, name: 'ledger', status: 'ACTIVE_HEALTHY', organization_slug: organization.id },
				settlesAt: null,
				publishableKey: ledgerKeys.publishable,
				secretKey: ledgerKeys.secret,
				deploys: [],
				app: noApp(),
				domains: [],
				functions: [fn(now, 'monthly-report', 3, 20 * day, 6 * day, true)],
				secrets: [{ name: 'REPORT_BUCKET', value: digestOf('ledger-bucket'), updated_at: new Date(now - 20 * day).toISOString() }],
				auth: defaultAuth(ledger),
				backups: okBackups(now, 30 * day, backupKey),
			},
			{
				project: { ref: postcard, name: 'postcard', status: 'ACTIVE_HEALTHY', organization_slug: organization.id },
				settlesAt: null,
				publishableKey: postcardKeys.publishable,
				secretKey: postcardKeys.secret,
				deploys: postcardDeploys,
				app: postcardApp,
				domains: [],
				functions: [],
				secrets: [],
				auth: defaultAuth(postcard),
				backups: {
					enabled: true,
					reachable: true,
					status: {
						state: 'starting',
						problems: null,
						window_from: null,
						window_to: null,
						wal: { closed_at: new Date(now - 4 * minute).toISOString(), spooled: 1 },
						base_backups: { newest_at: null },
					},
				},
			},
			{
				project: { ref: fieldnotes, name: 'fieldnotes', status: 'COMING_UP', organization_slug: organization.id },
				// Comes up while the visitor is looking around, as a new project does.
				settlesAt: now + 2 * minute,
				publishableKey: fieldnotesKeys.publishable,
				secretKey: fieldnotesKeys.secret,
				deploys: [],
				app: noApp(),
				domains: [],
				functions: [],
				secrets: [],
				auth: defaultAuth(fieldnotes),
				backups: { enabled: true, reachable: true, status: startingBackups() },
			},
			{
				// A site with no backend: a page of its own, and nothing in the cluster.
				project: { ref: flyer, name: 'flyer', status: 'INACTIVE', organization_slug: organization.id },
				settlesAt: null,
				publishableKey: flyerKeys.publishable,
				secretKey: flyerKeys.secret,
				deploys: flyerDeploys,
				app: noApp(),
				domains: [
					{
						host: 'flyer.example.com',
						url: 'https://flyer.example.com',
						state: 'ready',
						reason: '',
						created_at: new Date(now - 7 * day).toISOString(),
						dns: { type: 'CNAME', name: 'flyer.example.com', value: siteHost(flyer) },
					},
				],
				functions: [],
				secrets: [],
				auth: defaultAuth(flyer),
				backups: { enabled: true, reachable: true, status: startingBackups() },
			},
		],
		tokens: [
			{
				id: 'b3c1e0a2-7f44-4d2e-9a51-0c6f2d8e1a01',
				name: 'laptop',
				created_at: new Date(now - 15 * day).toISOString(),
				last_used_at: new Date(now - 40 * minute).toISOString(),
				expires_at: null,
				revoked_at: null,
			},
			{
				id: 'b3c1e0a2-7f44-4d2e-9a51-0c6f2d8e1a02',
				name: 'deploy action',
				created_at: new Date(now - 12 * day).toISOString(),
				last_used_at: new Date(now - 26 * hour).toISOString(),
				expires_at: new Date(now + 78 * day).toISOString(),
				revoked_at: null,
			},
			{
				id: 'b3c1e0a2-7f44-4d2e-9a51-0c6f2d8e1a03',
				name: 'old laptop',
				created_at: new Date(now - 60 * day).toISOString(),
				last_used_at: new Date(now - 16 * day).toISOString(),
				expires_at: null,
				revoked_at: new Date(now - 15 * day).toISOString(),
			},
			{
				id: 'b3c1e0a2-7f44-4d2e-9a51-0c6f2d8e1a04',
				name: 'workshop',
				created_at: new Date(now - 40 * day).toISOString(),
				last_used_at: new Date(now - 33 * day).toISOString(),
				expires_at: new Date(now - 10 * day).toISOString(),
				revoked_at: null,
			},
		],
	}
}
