// The fixture's two moving parts: the project, created and deleted through the
// environment's Make targets, and the port-forward the CLI needs to reach the
// project's Postgres, which the cluster does not expose.

import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { createServer } from 'node:net'
import { repoRoot, kubeconfigPath, keysFile, readProjectKeys, type ProjectKeys } from './env.ts'

const portForwardReadyMs = 30000

function run(command: string, args: string[], env: NodeJS.ProcessEnv = process.env): { status: number | null; output: string } {
	const result = spawnSync(command, args, { cwd: repoRoot, encoding: 'utf8', env })
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

export function createProject(name: string): ProjectKeys {
	const { status, output } = run('make', ['--no-print-directory', 'env-project-create', `NAME=${name}`])
	if (status !== 0) throw new Error(`make env-project-create NAME=${name} exited ${status}:\n${output}`)
	return readProjectKeys(name)
}

export function deleteProject(name: string): void {
	const { status, output } = run('make', ['--no-print-directory', 'env-project-delete', `NAME=${name}`])
	if (status !== 0) throw new Error(`make env-project-delete NAME=${name} exited ${status}:\n${output}`)
}

async function freePort(): Promise<number> {
	return await new Promise((resolve, reject) => {
		const server = createServer()
		server.once('error', reject)
		server.listen(0, '127.0.0.1', () => {
			const address = server.address()
			if (address === null || typeof address === 'string') {
				server.close()
				reject(new Error('cannot pick a free local port'))
				return
			}
			server.close(() => resolve(address.port))
		})
	})
}

export type PortForward = { localPort: number; stop: () => void }

// Bound to the pod the Service pointed at when it started, and the suite never
// restarts Postgres, so one forward lasts the run.
export async function startPortForward(projectName: string): Promise<PortForward> {
	const localPort = await freePort()
	const service = `svc/${projectName}-supabase-project-postgres`
	const child = spawn('kubectl', ['port-forward', '-n', projectName, service, `${localPort}:5432`], {
		env: { ...process.env, KUBECONFIG: kubeconfigPath },
		stdio: ['ignore', 'pipe', 'pipe'],
	})

	const stop = (): void => {
		if (child.exitCode === null && child.signalCode === null) child.kill('SIGTERM')
	}

	await new Promise<void>((resolve, reject) => {
		let seen = ''
		const timer = setTimeout(() => {
			stop()
			reject(new Error(`kubectl port-forward to ${service} did not start in ${portForwardReadyMs / 1000}s:\n${seen}`))
		}, portForwardReadyMs)
		const onData = (chunk: Buffer): void => {
			seen += chunk.toString()
			if (seen.includes(`Forwarding from 127.0.0.1:${localPort}`)) {
				clearTimeout(timer)
				resolve()
			}
		}
		child.stdout?.on('data', onData)
		child.stderr?.on('data', onData)
		child.once('exit', (code) => {
			clearTimeout(timer)
			reject(new Error(`kubectl port-forward to ${service} exited ${code}:\n${seen}`))
		})
	})

	return { localPort, stop }
}

export function databaseUrl(keys: ProjectKeys, localPort: number): string {
	return `postgresql://postgres:${encodeURIComponent(keys.dbPassword)}@127.0.0.1:${localPort}/postgres`
}

export type { ChildProcess }
export { keysFile }
