// The deploy action as a GitHub Actions runner runs it, and the two refusals that
// matter: a binary that does not match its checksum, and a token the platform
// refuses, neither of them printing the token.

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

type Run = { status: number | null; stdout: string; stderr: string; output: string }

// runner runs the action's script with the inputs a workflow passes, in the
// environment a runner gives it: GITHUB_OUTPUT is a file, the inputs are the
// environment, and nothing of this machine's own configuration is inherited.
// Asynchronous, so a fake platform in this process can answer while it runs.
async function runner(inputs: { address?: string; token?: string; project?: string; dir?: string; ca?: string }): Promise<Run & { outputs: string }> {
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
	const outputs = Object.fromEntries(
		run.outputs
			.split('\n')
			.filter((line) => line.includes('='))
			.map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]),
	)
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
	const server = await fakePlatform(label, (path) => {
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

// --- a platform of its own, for the two refusals ----------------------------------

type FakePlatform = { server: Server; port: number; ca: string }

// fakePlatform answers /cli/ on console.<label>.<domain> over HTTPS with a
// certificate of its own, the way a platform of another version would: the
// caller decides what each path answers.
async function fakePlatform(label: string, answer: (path: string) => { body: string }): Promise<FakePlatform> {
	const dir = privateDirectory('sibilla-action-fake-')
	const host = `console.${label}.${platform.domain}`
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
		'-keyout', join(dir, 'tls.key'), '-out', join(dir, 'tls.csr'), '-subj', `/CN=${host}`])
	const extensions = join(dir, 'ext.cnf')
	writeFileSync(extensions, `subjectAltName=DNS:${host}\nextendedKeyUsage=serverAuth\n`)
	openssl(['x509', '-req', '-in', join(dir, 'tls.csr'), '-CA', join(dir, 'ca.crt'), '-CAkey', join(dir, 'ca.key'),
		'-CAcreateserial', '-days', '2', '-out', join(dir, 'tls.crt'), '-extfile', extensions])

	const server: Server = createServer(
		{ cert: readFileSync(join(dir, 'tls.crt')), key: readFileSync(join(dir, 'tls.key')) },
		(request, response) => {
			const path = new URL(request.url ?? '/', `https://${host}`).pathname
			const { body } = answer(path)
			response.writeHead(200, { 'Content-Type': 'application/octet-stream' })
			response.end(body)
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
