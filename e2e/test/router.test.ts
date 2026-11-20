// The 5432 router: a TLS connection with the project's server name reaches that
// project's database, and a plaintext one gets the router's refusal. psql runs
// in the project's Postgres pod, where the binary already is.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import test from 'node:test'
import { suiteContext } from '../src/env.ts'
import { loginRole } from '../src/project.ts'
import { target } from '../src/target.ts'

const tlsRequired = 'this port needs TLS and the server name of a known project'

function kubectl(args: string[]): { status: number | null; output: string } {
	const result = spawnSync('kubectl', args, { encoding: 'utf8', env: { ...process.env, KUBECONFIG: target().kubeconfigPath() } })
	return { status: result.status, output: `${result.stdout ?? ''}${result.stderr ?? ''}` }
}

// The project's Postgres pod, which has psql and the project's own data.
function postgresPod(ref: string): string {
	const pods = kubectl(['get', 'pod', '-n', ref, '-l', 'app.kubernetes.io/name=postgres', '-o', 'jsonpath={.items[0].metadata.name}'])
	assert.equal(pods.status, 0, `cannot list the Postgres pod of ${ref}:\n${pods.output}`)
	const name = pods.output.trim()
	assert.notEqual(name, '', `the project ${ref} has no Postgres pod:\n${pods.output}`)
	return name
}

// The router's address inside the cluster. A client names the project in the
// TLS handshake and reaches the router by its Service, which is what hostaddr
// is for: host stays the name that goes into the ClientHello.
function routerAddr(): string {
	const ip = kubectl(['get', 'service', '-n', 'sibilla-system', 'sibilla-router', '-o', 'jsonpath={.spec.clusterIP}'])
	assert.equal(ip.status, 0, `cannot read the router Service:\n${ip.output}`)
	const clusterIP = ip.output.trim()
	assert.match(clusterIP, /^\d+\.\d+\.\d+\.\d+$/, `the router Service has no cluster IP: ${clusterIP}`)
	return clusterIP
}

// psql in the pod, with the connection string the test cares about. The
// password is the one a login role the platform minted carries: the suite
// never reads the project's own.
async function psql(ref: string, conninfo: string, sql: string): Promise<{ status: number | null; output: string }> {
	const role = await loginRole(ref)
	// Both the role name and the password are hex, so single quotes are safe;
	// they go through the shell inside the pod because kubectl exec has no
	// --env.
	const command = `PGPASSWORD='${role.password}' psql "${conninfo} user=${role.role}" -Atc ${JSON.stringify(sql)}`
	return kubectl(['exec', '-n', ref, postgresPod(ref), '-c', 'postgres', '--', 'sh', '-c', command])
}

test('a TLS connection through the router reaches the project’s own database', async () => {
	const { projectRef, dbHost, dbPort } = suiteContext()
	const addr = routerAddr()

	// The system identifier is per database instance: the same value on both
	// paths can only come from the same Postgres, and a different project's
	// would not match.
	const direct = await psql(projectRef, `host=${projectRef}-supabase-project-postgres dbname=postgres`, 'select system_identifier from pg_control_system()')
	assert.equal(direct.status, 0, `psql in the pod cannot read the project's own database:\n${direct.output}`)
	const want = direct.output.trim()
	assert.match(want, /^\d+$/, `the direct read gave no system identifier: ${want}`)

	const routed = await psql(projectRef, `host=${dbHost} hostaddr=${addr} port=${dbPort} dbname=postgres sslmode=require`, 'select system_identifier from pg_control_system()')
	assert.equal(routed.status, 0, `psql through the router failed:\n${routed.output}`)
	assert.equal(routed.output.trim(), want, `the router reached another database: ${routed.output.trim()} is not ${want}`)
})

test('a plaintext connection through the router is refused with its message', async () => {
	const { projectRef, dbHost, dbPort } = suiteContext()
	const addr = routerAddr()

	const plaintext = await psql(projectRef, `host=${dbHost} hostaddr=${addr} port=${dbPort} dbname=postgres sslmode=disable`, 'select 1')
	assert.notEqual(plaintext.status, 0, `a plaintext connection succeeded:\n${plaintext.output}`)
	assert.ok(
		plaintext.output.includes(tlsRequired),
		`the refusal is not the router's own message:\n${plaintext.output}`,
	)
})
