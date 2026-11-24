// The mail credentials, end to end. With SIBILLA_E2E_SMTP_AUTH=1 Mailpit requires
// STARTTLS and a password, so the magic link here takes the path a real
// provider does. Without it the test says so and does nothing.

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import test from 'node:test'
import { signInWithMagicLink } from '../src/clients.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const credentialsRequired = process.env.SIBILLA_E2E_SMTP_AUTH === '1'

// secretValue reads one key out of a Secret, decoded. The suite reads Secrets
// with kubectl the way the router and Studio tests do.
function secretValue(namespace: string, name: string, key: string): string {
	const result = spawnSync(
		'kubectl',
		['get', 'secret', '-n', namespace, name, '-o', `jsonpath={.data.${key}}`],
		{ encoding: 'utf8', env: { ...process.env, KUBECONFIG: target().kubeconfigPath() } },
	)
	if (result.status !== 0) {
		throw new Error(`cannot read ${namespace}/${name}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
	}
	const encoded = result.stdout.trim()
	if (encoded === '') throw new Error(`${namespace}/${name} has no ${key}`)
	return Buffer.from(encoded, 'base64').toString('utf8')
}

test(
	'a magic link goes out through a mail server that requires STARTTLS and a password',
	{ skip: credentialsRequired ? false : 'SIBILLA_E2E_SMTP_AUTH is not 1: the catcher asks for no credentials' },
	async () => {
		const { projectRef } = suiteContext()

		// The credentials the platform sends with are in the project's own
		// Secret, and they are not empty.
		const user = secretValue(projectRef, 'sibilla-smtp', 'user')
		const password = secretValue(projectRef, 'sibilla-smtp', 'password')
		assert.equal(user, 'sibilla', `the project sends mail as ${user}`)
		assert.notEqual(password, '', 'the project has an empty mail password')

		// The mail server takes nothing without them: a plain connection is
		// refused, which is what makes the sign-in below a real test of the
		// credentials path.
		const signedIn = await signInWithMagicLink('smtp-credentials')
		assert.notEqual(signedIn.id, '', 'the magic link gave no user')

		const { data, error } = await signedIn.client.auth.getUser()
		assert.equal(error, null, `auth.getUser() failed: ${error?.message}`)
		assert.equal(data.user?.email, signedIn.email)
	},
)

test('the platform can send a test message with its own settings', async () => {
	const { execFileSync } = await import('node:child_process')
	const args = [
		'exec',
		'-n',
		'sibilla-system',
		'deploy/sibilla-api',
		'--',
		'/sibilla-api',
		'admin',
		'test-mail',
		'--to',
		`test-mail-${Date.now()}@example.test`,
	]
	const env = { ...process.env, KUBECONFIG: target().kubeconfigPath() }
	const output = execFileSync('kubectl', args, { encoding: 'utf8', env, stdio: ['ignore', 'pipe', 'pipe'] })
	assert.match(output, /accepted the message for/, `admin test-mail printed ${output}`)

	// And the password is in nothing it printed.
	if (credentialsRequired) {
		const password = secretValue(suiteContext().projectRef, 'sibilla-smtp', 'password')
		assert.ok(!output.includes(password), 'admin test-mail printed the password')
	}
})
