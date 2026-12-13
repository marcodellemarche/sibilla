// The platform the suite runs against: SIBILLA_E2E_TARGET picks one, so no test
// file knows the domain, the ports, the kubeconfig or how a user is made.

import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { repoRoot } from './env.ts'

export type TargetName = 'local' | 'vm'

// bootstrapUser creates a user and its organization, issues it a token and
// sets its password.
export type BootstrapRequest = { email: string; orgSlug: string; orgName: string }

export type ConsoleCredentials = { email: string; password: string }

export type Target = {
	readonly name: TargetName
	// domain is what projects, the API, the console and Studio live under.
	readonly domain: string
	// httpsPort is the port the suite reaches those hosts on from this machine.
	readonly httpsPort: number
	// publicHttpsPort is the port the platform itself puts in its URLs, which
	// is not the one the suite reaches it on when the platform sits behind a
	// forwarded port. null means the URLs carry no port.
	readonly publicHttpsPort: number | null
	// httpPort answers only with a redirect to HTTPS.
	readonly httpPort: number
	readonly databasePort: number
	readonly apiUrl: string
	// platformAddress is what a person types at `sibilla login`: the domain and
	// the port the platform answers on.
	readonly platformAddress: string
	readonly consoleUrl: string
	// consolePublicUrl is the console as the platform prints it.
	readonly consolePublicUrl: string
	readonly browserArgs: string[]
	readonly mailpitApi: string
	// imageRegistry is where the suite pushes an image of its own and the name
	// the cluster pulls it by; null where there is none to push to.
	readonly imageRegistry: { push: string; cluster: string } | null
	// kubeconfigPath is the kubeconfig of the cluster the platform runs in.
	kubeconfigPath(): string
	// caCertPath is the CA that signs every HTTPS host of this target.
	caCertPath(): string
	// cliProfile writes the CLI profile of this platform and returns its path.
	cliProfile(directory: string): string
	projectUrl(ref: string): string
	// projectPublicUrl is the same host as the platform prints it.
	projectPublicUrl(ref: string): string
	databaseHost(ref: string): string
	// studioOrigin is the address the suite reaches a project's Studio on.
	studioOrigin(ref: string): string
	// siteOrigin is the address the suite reaches a project's site on.
	siteOrigin(ref: string): string
	// sitePublicOrigin is the same host as the platform prints it.
	sitePublicOrigin(ref: string): string
	// studioPublicOrigin is the same host as the platform prints it.
	studioPublicOrigin(ref: string): string
	// hostUrl turns a URL the platform printed into one the suite can reach.
	hostUrl(url: string): string
	// suiteEmail is the address of the user the rest of the suite signs in as.
	readonly suiteEmail: string
	// platformToken is the token of the suite's own user, bootstrapped when the
	// cache has none.
	platformToken(): string
	consoleCredentials(): ConsoleCredentials
	// bootstrapUser creates another user with its own organization and returns
	// its token and console password. The suite's own user and its cached files
	// are left as they were.
	bootstrapUser(request: BootstrapRequest): BootstrapResult
}

export type BootstrapResult = { token: string; password: string }

const suiteOrgSlug = 'personal'
const suiteOrgName = 'Personal'

function readOrEmpty(file: string): string {
	try {
		return readFileSync(file, 'utf8').trim()
	} catch {
		return ''
	}
}

function writePrivate(file: string, value: string): void {
	writeFileSync(file, `${value}\n`, { mode: 0o600 })
	chmodSync(file, 0o600)
}

// password keeps the suite's console password in a file, generating it once so
// a second run signs in with the password the first one set.
function password(file: string): string {
	const kept = readOrEmpty(file)
	if (kept !== '') return kept
	const generated = randomBytes(18).toString('base64url')
	mkdirSync(dirname(file), { recursive: true })
	writePrivate(file, generated)
	return generated
}

// base carries what both targets do the same way: the addresses built from the
// domain, the cached token and password, and the profile.
abstract class BaseTarget implements Target {
	abstract readonly name: TargetName

	abstract readonly domain: string

	abstract readonly httpsPort: number

	abstract readonly publicHttpsPort: number | null

	abstract readonly httpPort: number

	abstract readonly databasePort: number

	abstract readonly imageRegistry: { push: string; cluster: string } | null

	// cacheDir holds the token, the password and the kubeconfig of this target.
	protected abstract readonly cacheDir: string

	abstract kubeconfigPath(): string

	caCertPath(): string {
		return join(this.cacheDir, 'ca.crt')
	}

	// runBootstrap does the work of one bootstrap and returns its token.
	protected abstract runBootstrap(request: BootstrapRequest): BootstrapResult

	get apiUrl(): string {
		return `https://api.${this.domain}:${this.httpsPort}`
	}

	get platformAddress(): string {
		return `https://${this.domain}:${this.httpsPort}`
	}

	get consoleUrl(): string {
		return `https://console.${this.domain}:${this.httpsPort}`
	}

	get consolePublicUrl(): string {
		return `https://console.${this.domain}${this.publicHttpsPort === null ? '' : `:${this.publicHttpsPort}`}`
	}

	// browserArgs makes a browser reach the addresses the platform prints: an
	// origin is compared with its port, so a page cannot be opened on another.
	get browserArgs(): string[] {
		if (this.publicHttpsPort !== null) return []
		return [`--host-resolver-rules=MAP *.${this.domain}:443 127.0.0.1:${this.httpsPort}`]
	}

	get mailpitApi(): string {
		return `https://mail.${this.domain}:${this.httpsPort}/api/v1`
	}

	private get tokenFile(): string {
		return join(this.cacheDir, 'platform-token')
	}

	private get emailFile(): string {
		return join(this.cacheDir, 'platform-email')
	}

	private get passwordFile(): string {
		return join(this.cacheDir, 'platform-password')
	}

	// suiteEmail is the address of the user the rest of the suite signs in as.
	get suiteEmail(): string {
		return `sibilla-e2e@${this.domain}`
	}

	cliProfile(directory: string): string {
		const file = join(directory, 'cli-profile.yaml')
		writeFileSync(
			file,
			[
				`name: sibilla-${this.name}`,
				`api_url: ${this.apiUrl}`,
				`dashboard_url: ${this.consoleUrl}`,
				`project_host: ${this.domain}`,
				'',
			].join('\n'),
		)
		return file
	}

	projectUrl(ref: string): string {
		return `https://${ref}.${this.domain}:${this.httpsPort}`
	}

	// projectPublicUrl is the same host as the platform prints it.
	projectPublicUrl(ref: string): string {
		return `https://${ref}.${this.domain}${this.publicHttpsPort === null ? '' : `:${this.publicHttpsPort}`}`
	}

	databaseHost(ref: string): string {
		return `db.${ref}.${this.domain}`
	}

	studioOrigin(ref: string): string {
		return `https://${ref}.studio.${this.domain}:${this.httpsPort}`
	}

	siteOrigin(ref: string): string {
		return `https://${ref}.site.${this.domain}:${this.httpsPort}`
	}

	sitePublicOrigin(ref: string): string {
		return `https://${ref}.site.${this.domain}${this.publicHttpsPort === null ? '' : `:${this.publicHttpsPort}`}`
	}

	studioPublicOrigin(ref: string): string {
		return `https://${ref}.studio.${this.domain}${this.publicHttpsPort === null ? '' : `:${this.publicHttpsPort}`}`
	}

	hostUrl(url: string): string {
		const parsed = new URL(url)
		const underDomain = parsed.hostname === this.domain || parsed.hostname.endsWith(`.${this.domain}`)
		if (!underDomain || parsed.port !== '') return url
		parsed.port = String(this.httpsPort)
		return parsed.toString()
	}

	platformToken(): string {
		return this.suiteUser().token
	}

	consoleCredentials(): ConsoleCredentials {
		// The same user as the token, bootstrapped with it when the cache has
		// nothing usable: the password belongs to the address the platform set it
		// for, so a stale one is as useless as a stale token.
		const user = this.suiteUser()
		return { email: user.email, password: user.password }
	}

	bootstrapUser(request: BootstrapRequest): BootstrapResult {
		const saved = [this.tokenFile, this.emailFile, this.passwordFile].map((file) => ({
			file,
			content: readOrEmpty(file),
		}))
		try {
			return this.runBootstrap(request)
		} finally {
			for (const { file, content } of saved) {
				if (content === '') continue
				writePrivate(file, content)
			}
		}
	}

	// suiteUser is memoised. The first call reuses the cached token when the
	// platform still accepts it and bootstraps the suite's user otherwise, which
	// is what a cluster thrown away since the last run needs.
	private suite: BootstrapResult & { email: string } | null = null

	private suiteUser(): BootstrapResult & { email: string } {
		if (this.suite !== null) return this.suite
		const cached = readOrEmpty(this.tokenFile)
		const keptPassword = readOrEmpty(this.passwordFile)
		if (cached !== '' && keptPassword !== '' && this.accepts(cached)) {
			this.suite = { token: cached, password: keptPassword, email: readOrEmpty(this.emailFile) || this.suiteEmail }
			return this.suite
		}
		console.log(`   > no usable platform token for ${this.name}, bootstrapping ${this.suiteEmail}`)
		const result = this.runBootstrap({ email: this.suiteEmail, orgSlug: suiteOrgSlug, orgName: suiteOrgName })
		mkdirSync(this.cacheDir, { recursive: true })
		writePrivate(this.tokenFile, result.token)
		writePrivate(this.emailFile, this.suiteEmail)
		writePrivate(this.passwordFile, result.password)
		this.suite = { ...result, email: this.suiteEmail }
		return this.suite
	}

	// accepts says whether the platform still knows a cached token, so a token
	// of a cluster that was thrown away does not fail every test with 401.
	private accepts(token: string): boolean {
		const result = spawnSync(
			'curl',
			['-fsS', '--cacert', this.caCertPath(), '-o', '/dev/null', '-m', '10', '-H', `Authorization: Bearer ${token}`, `${this.apiUrl}/v1/organizations`],
			{ encoding: 'utf8', timeout: 20000 },
		)
		return result.status === 0
	}
}

// localTarget is the platform `make env-up` runs in k3d on this machine.
class LocalTarget extends BaseTarget {
	readonly name = 'local'

	readonly domain = 'sibilla.localhost'

	readonly httpsPort = 18443

	// scripts/env.sh renders the platform with this port in its URLs, so they
	// already carry the one the suite reaches it on.
	readonly publicHttpsPort = 18443

	readonly httpPort = 18000

	readonly databasePort = Number(process.env.SIBILLA_E2E_ROUTER_PORT ?? 5432)

	// The registry scripts/env.sh makes for the platform's own images.
	readonly imageRegistry = { push: 'localhost:12345', cluster: 'k3d-sibilla-dev-registry:12345' }

	protected readonly cacheDir = join(repoRoot, '.cache', 'local-env')

	kubeconfigPath(): string {
		return join(this.cacheDir, 'kubeconfig')
	}

	// runBootstrap goes through make env-bootstrap, the same command a person
	// runs: it bootstraps in the API pod, sets the console password and writes
	// the token and the password to the cache.
	protected runBootstrap(request: BootstrapRequest): BootstrapResult {
		const result = spawnSync(
			'make',
			['--no-print-directory', 'env-bootstrap', `EMAIL=${request.email}`, `ORG_SLUG=${request.orgSlug}`, `ORG_NAME=${request.orgName}`],
			{ cwd: repoRoot, encoding: 'utf8' },
		)
		if (result.status !== 0) {
			throw new Error(`make env-bootstrap exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		const token = readOrEmpty(join(this.cacheDir, 'platform-token'))
		const keptPassword = readOrEmpty(join(this.cacheDir, 'platform-password'))
		if (token === '') throw new Error(`make env-bootstrap wrote no token into ${this.cacheDir}`)
		if (keptPassword === '') throw new Error(`make env-bootstrap wrote no password into ${this.cacheDir}`)
		return { token, password: keptPassword }
	}
}

// boxRunning says whether the throwaway server is the container rather than the
// VM: both keep their kubeconfig in .cache/vm, so only one of them can be up.
function boxRunning(): boolean {
	const result = spawnSync('docker', ['inspect', '-f', '{{.State.Running}}', 'sibilla-box'], { encoding: 'utf8' })
	return result.status === 0 && result.stdout.trim() === 'true'
}

// vmTarget is the platform the bundle installs on a throwaway server: the VM
// `make vm-install` installs on, or the container `make box-install` installs
// on. The suite reaches either through the same published ports: HTTPS on 18443
// for its 443, HTTP on 18080 for its 80, the router on 5432 and the Kubernetes
// API on 6443.
export class VmTarget extends BaseTarget {
	readonly name = 'vm'

	readonly imageRegistry = null

	readonly domain = 'vm.sibilla.localhost'

	readonly httpsPort = 18443

	// The install is on port 443, so the platform's own URLs carry no port.
	readonly publicHttpsPort = null

	readonly httpPort = 18080

	readonly databasePort = 5432

	protected readonly cacheDir = join(repoRoot, '.cache', 'vm')

	kubeconfigPath(): string {
		const file = join(this.cacheDir, 'kubeconfig')
		if (existsSync(file)) return file
		// Whichever throwaway server runs owns how to reach it: both copy the
		// k3s kubeconfig here, with its server on the port they publish.
		const script = boxRunning() ? 'box.sh' : 'vm.sh'
		const result = spawnSync(join(repoRoot, 'scripts', script), ['kubeconfig'], { cwd: repoRoot, encoding: 'utf8' })
		if (result.status !== 0) {
			throw new Error(`scripts/${script} kubeconfig exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		return file
	}

	private kubectl(args: string[], input?: string): string {
		const result = spawnSync('kubectl', args, {
			encoding: 'utf8',
			env: { ...process.env, KUBECONFIG: this.kubeconfigPath() },
			...(input === undefined ? {} : { input }),
		})
		if (result.status !== 0) {
			throw new Error(`kubectl ${args.join(' ')} exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
		}
		return result.stdout.trim()
	}

	// runBootstrap runs the API's own bootstrap command in the API pod, the way
	// scripts/env.sh does on the local environment. The password goes in on
	// stdin, so it is in no command line.
	protected runBootstrap(request: BootstrapRequest): BootstrapResult {
		const keptPassword = password(join(this.cacheDir, 'platform-password'))
		const pod = this.kubectl([
			'get', 'pod', '-n', 'sibilla-system', '-l', 'app=sibilla-api', '-o', 'jsonpath={.items[0].metadata.name}',
		])
		if (pod === '') throw new Error('the VM has no API pod: is the platform installed?')
		const token = this.kubectl(
			[
				'exec', '-i', '-n', 'sibilla-system', pod, '--', '/sibilla-api', 'admin', 'bootstrap',
				'--email', request.email,
				'--org-slug', request.orgSlug,
				'--org-name', request.orgName,
				'--max-projects', '10',
				'--token-name', `e2e-${Date.now()}`,
				'--password-stdin',
			],
			`${keptPassword}\n`,
		)
		if (token === '') throw new Error('the admin bootstrap printed no token')
		return { token, password: keptPassword }
	}
}

let chosen: Target | null = null

// target is the platform this run talks to: `vm` or, by default, the local
// environment.
export function target(): Target {
	if (chosen !== null) return chosen
	const name = (process.env.SIBILLA_E2E_TARGET ?? 'local').trim()
	switch (name) {
		case 'local':
			chosen = new LocalTarget()
			break
		case 'vm':
			chosen = new VmTarget()
			break
		default:
			throw new Error(`SIBILLA_E2E_TARGET is ${JSON.stringify(name)}: it is local or vm`)
	}
	return chosen
}
