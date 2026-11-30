// The deploy action as a GitHub Actions runner runs it, and the two refusals that
// matter: a binary that does not match its checksum, and a token the platform
// refuses, neither of them printing the token. A deploy of an image runs against
// a fake platform that serves the real CLI, so no image is built or pulled.

import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { chmodSync, readFileSync, writeFileSync } from 'node:fs'
import { createServer, type Server } from 'node:https'
import { join } from 'node:path'
import test from 'node:test'
import { privateDirectory } from '../src/cli.ts'
import { repoRoot, suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const { projectRef } = suiteContext()
const platform = target()
const actionScript = join(repoRoot, 'actions', 'deploy', 'deploy.sh')

// The token the wrong-token test sends: the platform's own shape, so the refusal
// is the platform's and not the CLI's own check of the shape.
const refusedToken = `sbp_${randomBytes(24).toString('hex')}`

// The one project, token, image and deploy of the fake platform that deploys an
// image. The token is the only one it takes.
const fakeProject = { ref: 'actionimagefakeplatf', name: 'action-app' }
const fakeToken = `sbp_${randomBytes(24).toString('hex')}`
const fakeImage = 'ghcr.io/example/app:0123456'
const fakeDeployNumber = 7

type Run = { status: number | null; stdout: string; stderr: string; output: string }

// Runs the action's script as a runner would, inheriting nothing from this machine.
// Asynchronous, so a fake platform in this process can answer while it runs.
type Inputs = {
	address?: string
	token?: string
	project?: string
	dir?: string
	image?: string
	port?: string
	memory?: string
	ca?: string
}

async function runner(inputs: Inputs): Promise<Run & { outputs: string }> {
	const work = privateDirectory('sibilla-action-')
	const outputFile = join(work, 'github-output')
	writeFileSync(outputFile, '')
	const env: NodeJS.ProcessEnv = {
		PATH: process.env.PATH ?? '',
		HOME: work,
		TMPDIR: work,
		RUNNER_TEMP: work,
		GITHUB_OUTPUT: outputFile,
		SIBILLA_DEPLOY_ADDRESS: inputs.address ?? '',
		SIBILLA_DEPLOY_TOKEN: inputs.token ?? '',
		SIBILLA_DEPLOY_PROJECT: inputs.project ?? '',
		SIBILLA_DEPLOY_DIR: inputs.dir ?? '',
		SIBILLA_DEPLOY_IMAGE: inputs.image ?? '',
		SIBILLA_DEPLOY_PORT: inputs.port ?? '',
		SIBILLA_DEPLOY_MEMORY: inputs.memory ?? '',
		SIBILLA_DEPLOY_CA: inputs.ca ?? '',
	}
	const result = await new Promise<{ status: number | null; stdout: string; stderr: string }>((resolve) => {
		const child = spawn('bash', [actionScript], { env, stdio: ['ignore', 'pipe', 'pipe'] })
		let stdout = ''
		let stderr = ''
		child.stdout.on('data', (chunk: Buffer) => {
			stdout += chunk.toString()
		})
		child.stderr.on('data', (chunk: Buffer) => {
			stderr += chunk.toString()
		})
		child.once('close', (status) => resolve({ status, stdout, stderr }))
	})
	return {
		status: result.status,
		stdout: result.stdout,
		stderr: result.stderr,
		output: `${result.stdout}${result.stderr}`,
		outputs: readFileSync(outputFile, 'utf8'),
	}
}

// builtFolder is a small built app of its own: index.html carrying the marker,
// which is how the site says which deploy it serves.
function builtFolder(marker: string): string {
	const dir = privateDirectory('sibilla-action-site-')
	writeFileSync(join(dir, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	return dir
}

// served asks the project's site for its home page.
async function served(): Promise<{ status: number; body: string }> {
	const response = await fetch(`${platform.siteOrigin(projectRef)}/`, { signal: AbortSignal.timeout(30000) })
	return { status: response.status, body: await response.text() }
}

// versionOf reads the version line of a SHA256SUMS the platform serves.
function versionOf(sums: string): string {
	const line = sums.split('\n')[0] ?? ''
	assert.match(line, /^# sibilla \S+$/, `the first line of SHA256SUMS is ${JSON.stringify(line)}`)
	return line.slice('# sibilla '.length).trim()
}

test('the action downloads the platform’s CLI, deploys, and sets url and number', async () => {
	const marker = `action-${randomBytes(4).toString('hex')}`
	const run = await runner({
		address: platform.platformAddress,
		token: platform.platformToken(),
		project: projectRef,
		dir: builtFolder(marker),
		ca: readFileSync(platform.caCertPath(), 'utf8'),
	})
	assert.equal(run.status, 0, `the action exited ${run.status}:\n${run.output}`)

	// The token is in no line of the log, on a run that worked either.
	assert.ok(!run.output.includes(platform.platformToken()), 'the action printed the access token')

	// The two outputs, as a workflow reads them out of GITHUB_OUTPUT.
	const outputs = outputsOf(run.outputs)
	assert.equal(outputs.url, platform.sitePublicOrigin(projectRef), `the url output is ${outputs.url}`)
	assert.match(outputs.number ?? '', /^[0-9]+$/, `the number output is ${outputs.number}`)
	assert.match(run.output, new RegExp(`is live at ${outputs.url.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`))

	// It really deployed: the site serves this folder's page.
	const page = await served()
	assert.equal(page.status, 200, `the site answered ${page.status}`)
	assert.match(page.body, new RegExp(marker), 'the site does not serve the folder the action deployed')
})

test('the CLI the platform serves is the version the platform says it runs', async () => {
	const sums = await fetch(`${platform.consoleUrl}/cli/SHA256SUMS`, { signal: AbortSignal.timeout(30000) })
	assert.equal(sums.status, 200, `GET /cli/SHA256SUMS answered ${sums.status}`)
	const text = await sums.text()
	const servedVersion = versionOf(text)

	// The console's own build says which version it is: the two are the same
	// string, so the CLI a runner downloads is the CLI of the server it deploys to.
	const consoleVersion = sums.headers.get('x-sibilla-version')
	assert.equal(consoleVersion, servedVersion, `the console says it is ${consoleVersion} and serves a CLI of ${servedVersion}`)

	// The runner downloads the binary for this machine and asks it.
	const arch = process.arch === 'arm64' ? 'arm64' : 'amd64'
	const os = process.platform === 'darwin' ? 'darwin' : 'linux'
	const name = `sibilla-${os}-${arch}`
	const binary = await fetch(`${platform.consoleUrl}/cli/${name}`, { signal: AbortSignal.timeout(120000) })
	assert.equal(binary.status, 200, `GET /cli/${name} answered ${binary.status}`)
	const bytes = Buffer.from(await binary.arrayBuffer())

	// The checksum the platform publishes is the checksum of what it served.
	const line = text.split('\n').find((one) => one.endsWith(`  ${name}`))
	assert.ok(line !== undefined, `SHA256SUMS has no line for ${name}:\n${text}`)
	const want = line.slice(0, line.indexOf(' '))
	assert.equal(createHash('sha256').update(bytes).digest('hex'), want, `${name} does not match its own SHA256SUMS`)

	const dir = privateDirectory('sibilla-action-cli-')
	const file = join(dir, name)
	writeFileSync(file, bytes)
	chmodSync(file, 0o755)
	const version = spawnSync(file, ['version'], { encoding: 'utf8', env: { PATH: process.env.PATH ?? '', HOME: dir } })
	assert.equal(version.status, 0, `the downloaded ${name} exited ${version.status}:\n${version.stderr}`)
	assert.equal(
		(version.stdout ?? '').split('\n')[0],
		`sibilla ${servedVersion}`,
		`the downloaded ${name} says ${JSON.stringify((version.stdout ?? '').split('\n')[0])} and the platform publishes ${servedVersion}`,
	)
})

test('a binary that does not match the checksum is refused, and the token is not printed', async () => {
	const marker = `action-checksum-${randomBytes(4).toString('hex')}`
	const label = `checksum-${randomBytes(3).toString('hex')}`
	// The checksums describe one binary and the platform serves another, which is
	// what a half-replaced image looks like.
	const server = await fakePlatform(label, ({ path }) => {
		if (path.endsWith('/SHA256SUMS')) {
			const sha = createHash('sha256').update('the binary the checksums describe').digest('hex')
			return {
				body: `# sibilla 0.0.0-test\n${sha}  sibilla-linux-amd64\n${sha}  sibilla-linux-arm64\n` +
					`${sha}  sibilla-darwin-amd64\n${sha}  sibilla-darwin-arm64\n`,
			}
		}
		return { body: 'the binary this platform serves instead' }
	})
	try {
		const run = await runner({
			address: `https://${label}.${platform.domain}:${server.port}`,
			token: platform.platformToken(),
			project: projectRef,
			dir: builtFolder(marker),
			ca: server.ca,
		})
		assert.equal(run.status, 1, `the action exited ${run.status}, want 1:\n${run.output}`)
		assert.match(run.stderr, /refusing to run it/, `the refusal is not about the checksum:\n${run.stderr}`)
		assert.match(run.stderr, /SHA-256/, `the refusal names no checksum:\n${run.stderr}`)
		assert.ok(!run.output.includes(platform.platformToken()), 'the refused run printed the access token')
		// Nothing was deployed: the site still serves what it served before.
		assert.ok(!(await served()).body.includes(marker), 'a refused download still deployed')
	} finally {
		await close(server)
	}
})

test('a token the platform refuses fails with the platform’s message and does not print the token', async () => {
	const marker = `action-token-${randomBytes(4).toString('hex')}`
	const run = await runner({
		address: platform.platformAddress,
		token: refusedToken,
		project: projectRef,
		dir: builtFolder(marker),
		ca: readFileSync(platform.caCertPath(), 'utf8'),
	})
	assert.equal(run.status, 1, `the action exited ${run.status}, want 1:\n${run.output}`)
	assert.match(run.stderr, /the platform refused the access token/, `the refusal is not the platform's:\n${run.stderr}`)
	assert.ok(!run.output.includes(refusedToken), 'the refused run printed the access token')
	assert.equal(run.outputs.trim(), '', `the refused run wrote ${JSON.stringify(run.outputs)} to GITHUB_OUTPUT`)
	assert.ok(!(await served()).body.includes(marker), 'a refused sign-in still deployed')
})

test('an image is deployed with its port and memory, waited for, and sets url and number', async () => {
	const label = `image-${randomBytes(3).toString('hex')}`
	const fake = await imagePlatform(label, () => ({ state: 'ready', live: true, reason: '' }))
	try {
		const run = await runner({
			address: fake.address,
			token: fakeToken,
			project: fakeProject.name,
			image: fakeImage,
			port: '8080',
			memory: '256',
			ca: fake.platform.ca,
		})
		assert.equal(run.status, 0, `the action exited ${run.status}:\n${run.output}`)
		assert.ok(!run.output.includes(fakeToken), 'the action printed the access token')

		// The deploy names the image, the port and the memory, and nothing else.
		const sent = fake.calls.filter((call) => call.method === 'POST')
		assert.equal(sent.length, 1, `the action sent ${sent.length} deploys`)
		const [deploy] = sent
		assert.ok(deploy !== undefined)
		assert.equal(deploy.path, `/platform/projects/${fakeProject.ref}/site/deploys`)
		assert.deepEqual(JSON.parse(deploy.body), { image: fakeImage, port: 8080, memory_mib: 256 })
		// It waited: the deploy was asked for until it was ready.
		assert.ok(
			fake.calls.some((call) => call.method === 'GET' && call.path.endsWith(`/site/deploys/${fakeDeployNumber}`)),
			'the action did not wait for the deploy',
		)

		const outputs = outputsOf(run.outputs)
		assert.equal(outputs.url, fake.siteUrl, `the url output is ${outputs.url}`)
		assert.equal(outputs.number, String(fakeDeployNumber), `the number output is ${outputs.number}`)
		assert.match(run.output, /is live at /)
	} finally {
		await close(fake.platform)
	}
})

test('an image deploy that fails fails the job with the platform’s reason and the app’s last lines', async () => {
	const label = `image-failed-${randomBytes(3).toString('hex')}`
	const reason = 'the container crashed: exit code 1\nError: Cannot find module \'/app/server.js\''
	const fake = await imagePlatform(label, () => ({ state: 'failed', live: false, reason }))
	try {
		const run = await runner({
			address: fake.address,
			token: fakeToken,
			project: fakeProject.ref,
			image: fakeImage,
			ca: fake.platform.ca,
		})
		assert.equal(run.status, 1, `the action exited ${run.status}, want 1:\n${run.output}`)
		assert.match(
			run.stderr,
			new RegExp(`error: deploy ${fakeDeployNumber} of ${fakeProject.name} failed: the container crashed: exit code 1`),
			`the failure does not carry the platform's reason:\n${run.stderr}`,
		)
		assert.match(run.stderr, /Cannot find module '\/app\/server\.js'/, `the app's last lines are not in the log:\n${run.stderr}`)
		// Without a port or a memory the platform's defaults apply: the body names
		// the image only.
		const sent = fake.calls.find((call) => call.method === 'POST')
		assert.ok(sent !== undefined, 'the action sent no deploy')
		assert.deepEqual(JSON.parse(sent.body), { image: fakeImage })
		assert.equal(run.outputs.trim(), '', `the failed run wrote ${JSON.stringify(run.outputs)} to GITHUB_OUTPUT`)
		assert.ok(!run.output.includes(fakeToken), 'the failed run printed the access token')
	} finally {
		await close(fake.platform)
	}
})

test('a folder and an image together, or a port for a folder, are refused before any download', async () => {
	const refusals: Array<{ inputs: Inputs; message: RegExp }> = [
		{ inputs: { dir: 'dist', image: fakeImage }, message: /the dir and image inputs are both set/ },
		{ inputs: {}, message: /the dir and image inputs are both empty/ },
		{ inputs: { dir: 'dist', port: '3000' }, message: /the port and memory inputs are for an image/ },
	]
	for (const { inputs, message } of refusals) {
		const run = await runner({ address: platform.platformAddress, token: fakeToken, project: fakeProject.name, ...inputs })
		assert.equal(run.status, 1, `${JSON.stringify(inputs)}: the action exited ${run.status}, want 1:\n${run.output}`)
		assert.match(run.stderr, message, `${JSON.stringify(inputs)}: the refusal is not the one expected:\n${run.stderr}`)
		assert.doesNotMatch(run.output, /downloading/, `${JSON.stringify(inputs)}: the action downloaded the CLI anyway`)
	}
})

// outputsOf reads GITHUB_OUTPUT the way a workflow does: one name=value a line.
function outputsOf(file: string): Record<string, string> {
	return Object.fromEntries(
		file
			.split('\n')
			.filter((line) => line.includes('='))
			.map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]),
	)
}

// --- a platform of its own ---------------------------------------------------------

type FakeCall = { method: string; host: string; path: string; authorization: string; body: string }
type FakeAnswer = { status?: number; body: string | Buffer; headers?: Record<string, string> }
type FakePlatform = { server: Server; port: number; ca: string }

// fakePlatform answers on console.<label>.<domain> and api.<label>.<domain> over
// HTTPS with a certificate of its own, the way a platform of another version
// would: the caller decides what each request answers.
async function fakePlatform(label: string, answer: (call: FakeCall) => FakeAnswer): Promise<FakePlatform> {
	const dir = privateDirectory('sibilla-action-fake-')
	const hosts = [`console.${label}.${platform.domain}`, `api.${label}.${platform.domain}`]
	const config = join(dir, 'ca.cnf')
	writeFileSync(
		config,
		'[req]\ndistinguished_name=dn\nx509_extensions=ca\n[dn]\n[ca]\n' +
			'basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n',
	)
	const openssl = (args: string[]): void => {
		const result = spawnSync('openssl', args, { encoding: 'utf8' })
		assert.equal(result.status, 0, `openssl ${args.join(' ')} exited ${result.status}:\n${result.stderr}`)
	}
	openssl(['req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes',
		'-keyout', join(dir, 'ca.key'), '-out', join(dir, 'ca.crt'), '-days', '2',
		'-subj', '/CN=Sibilla action test CA', '-config', config])
	openssl(['req', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes',
		'-keyout', join(dir, 'tls.key'), '-out', join(dir, 'tls.csr'), '-subj', `/CN=${hosts[0]}`])
	const extensions = join(dir, 'ext.cnf')
	writeFileSync(extensions, `subjectAltName=${hosts.map((host) => `DNS:${host}`).join(',')}\nextendedKeyUsage=serverAuth\n`)
	openssl(['x509', '-req', '-in', join(dir, 'tls.csr'), '-CA', join(dir, 'ca.crt'), '-CAkey', join(dir, 'ca.key'),
		'-CAcreateserial', '-days', '2', '-out', join(dir, 'tls.crt'), '-extfile', extensions])

	const server: Server = createServer(
		{ cert: readFileSync(join(dir, 'tls.crt')), key: readFileSync(join(dir, 'tls.key')) },
		(request, response) => {
			let body = ''
			request.on('data', (chunk: Buffer) => {
				body += chunk.toString()
			})
			request.on('end', () => {
				const host = (request.headers.host ?? '').replace(/:\d+$/, '')
				const call: FakeCall = {
					method: request.method ?? 'GET',
					host,
					path: new URL(request.url ?? '/', `https://${host}`).pathname,
					authorization: request.headers.authorization ?? '',
					body,
				}
				const { status, body: answerBody, headers } = answer(call)
				response.writeHead(status ?? 200, { 'Content-Type': 'application/octet-stream', ...headers })
				response.end(answerBody)
			})
		},
	)
	// Every name under .localhost resolves to ::1 first, so the server listens
	// there as well as on IPv4.
	await new Promise<void>((resolve, reject) => {
		server.once('error', reject)
		server.listen(0, resolve)
	})
	const address = server.address()
	assert.ok(address !== null && typeof address === 'object', 'the fake platform has no port')
	return { server, port: address.port, ca: readFileSync(join(dir, 'ca.crt'), 'utf8') }
}

async function close(platform: FakePlatform): Promise<void> {
	await new Promise<void>((resolve) => platform.server.close(() => resolve()))
}

type ImagePlatform = { platform: FakePlatform; address: string; siteUrl: string; calls: FakeCall[] }

// imagePlatform is a platform with one project that serves the real CLI of the
// environment, takes a deploy of an image as pending, and then answers it the
// way ending says. It records every API call, and refuses any other token.
async function imagePlatform(
	label: string,
	ending: () => { state: string; live: boolean; reason: string },
): Promise<ImagePlatform> {
	const sumsAnswer = await fetch(`${platform.consoleUrl}/cli/SHA256SUMS`, { signal: AbortSignal.timeout(30000) })
	assert.equal(sumsAnswer.status, 200, `GET /cli/SHA256SUMS answered ${sumsAnswer.status}`)
	const sums = await sumsAnswer.text()
	const version = versionOf(sums)
	const arch = process.arch === 'arm64' ? 'arm64' : 'amd64'
	const os = process.platform === 'darwin' ? 'darwin' : 'linux'
	const name = `sibilla-${os}-${arch}`
	const binaryAnswer = await fetch(`${platform.consoleUrl}/cli/${name}`, { signal: AbortSignal.timeout(120000) })
	assert.equal(binaryAnswer.status, 200, `GET /cli/${name} answered ${binaryAnswer.status}`)
	const binary = Buffer.from(await binaryAnswer.arrayBuffer())

	const siteUrl = `https://${fakeProject.ref}.site.${label}.${platform.domain}`
	const deploy = (state: string, live: boolean, reason: string): string =>
		JSON.stringify({
			number: fakeDeployNumber,
			url: siteUrl,
			created_at: '2026-11-30T12:00:00Z',
			created_by: 'action@example.com',
			live,
			files: 0,
			bytes: 0,
			kind: 'image',
			image: fakeImage,
			digest: `sha256:${'ab'.repeat(32)}`,
			port: 3000,
			memory_mib: 512,
			state,
			reason,
		})
	const json = (body: string, status = 200): FakeAnswer => ({ status, body, headers: { 'Content-Type': 'application/json' } })

	const calls: FakeCall[] = []
	const server = await fakePlatform(label, (call) => {
		if (call.host.startsWith('console.')) {
			if (call.path === '/cli/SHA256SUMS') return { body: sums, headers: { 'X-Sibilla-Version': version } }
			if (call.path === `/cli/${name}`) return { body: binary }
			return { status: 404, body: '' }
		}
		calls.push(call)
		if (call.authorization !== `Bearer ${fakeToken}`) return json('{"message":"invalid token"}', 401)
		const site = `/platform/projects/${fakeProject.ref}/site`
		if (call.method === 'GET' && call.path === '/v1/profile') {
			return json(JSON.stringify({ gotrue_id: 'action', primary_email: 'action@example.com', username: 'action' }))
		}
		if (call.method === 'GET' && call.path === '/v1/projects') {
			return json(JSON.stringify([{ ...fakeProject, status: 'ACTIVE_HEALTHY' }]))
		}
		if (call.method === 'POST' && call.path === `${site}/deploys`) return json(deploy('pending', false, ''), 202)
		if (call.method === 'GET' && call.path === `${site}/deploys/${fakeDeployNumber}`) {
			const { state, live, reason } = ending()
			return json(deploy(state, live, reason))
		}
		return json('{"message":"not a route of this fake"}', 404)
	})
	return { platform: server, address: `https://${label}.${platform.domain}:${server.port}`, siteUrl, calls }
}
