// A project's own auth mail, set through the API, is the mail Mailpit gets;
// cleared, also when a test fails, the next mail is the platform's default in
// the project's name again.

import assert from 'node:assert/strict'
import test, { after } from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { sleep } from '../src/clients.ts'
import { suiteContext } from '../src/env.ts'
import { apiRequest } from '../src/keys.ts'
import { target } from '../src/target.ts'

const { projectName, projectRef, projectUrl, publishableKey, secretKey } = suiteContext()
const configPath = `/v1/projects/${projectRef}/config/auth`

// marker is in the template and nowhere else, so the mail that carries it is
// the project's own and not the platform's.
const marker = `notes-e2e-${Date.now()}`
const sender = 'notes@example.test'
const senderName = 'Notes e2e'
const subject = `Sign in to Notes ${marker}`
const defaultSubject = `Sign in to ${projectName}`
const template = `<html><body><h2>${marker}</h2><p><a href="{{ .ConfirmationURL }}">Sign in to Notes</a></p><p>{{ .Email }}</p></body></html>`

const cleared = {
	smtp_admin_email: '',
	smtp_sender_name: '',
	mailer_subjects_magic_link: '',
	mailer_templates_magic_link_content: '',
}

type Mail = { from: { Name: string; Address: string }; subject: string; html: string; link: string }

// theDefault is the mail a project with no settings of its own sends, read
// before anything is set.
let theDefault: Mail | null = null
let changed = false

async function patchConfig(body: Record<string, unknown>): Promise<{ status: number; body: any }> {
	const response = await apiRequest(configPath, target().platformToken(), {
		method: 'PATCH',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(body),
	})
	return { status: response.status, body: await response.json().catch(() => null) }
}

async function readConfig(): Promise<Record<string, unknown>> {
	const response = await apiRequest(configPath)
	assert.equal(response.status, 200, `GET config/auth answered ${response.status}`)
	return (await response.json()) as Record<string, unknown>
}

function kubectl(args: string[]): string {
	const result = spawnSync('kubectl', args, {
		encoding: 'utf8',
		env: { ...process.env, KUBECONFIG: target().kubeconfigPath() },
	})
	if (result.status !== 0) {
		throw new Error(`kubectl ${args.join(' ')} exited ${result.status}:\n${result.stdout ?? ''}${result.stderr ?? ''}`)
	}
	return result.stdout.trim()
}

// authEnv is the environment of the one running auth pod, once its Deployment
// has no rollout in flight; null while it has one.
function authEnv(): Map<string, string> | null {
	const deploy = `${projectRef}-supabase-project-auth`
	const running = kubectl(['-n', projectRef, 'get', 'pods', '-l', 'app.kubernetes.io/name=auth',
		'-o', 'jsonpath={range .items[?(@.status.phase=="Running")]}{.metadata.name}{"\\n"}{end}'])
	const pods = running.split('\n').filter((name) => name.trim() !== '')
	const generation = kubectl(['-n', projectRef, 'get', 'deployment', deploy, '-o', 'jsonpath={.metadata.generation}'])
	const [seen, updated, wanted] = kubectl([
		'-n', projectRef, 'get', 'deployment', deploy,
		'-o', 'jsonpath={.status.observedGeneration}/{.status.updatedReplicas}/{.spec.replicas}',
	]).split('/')
	if (pods.length !== 1 || seen !== generation || updated !== wanted || wanted === '0') return null
	let printed: string
	try {
		printed = kubectl(['-n', projectRef, 'exec', pods[0] as string, '--', 'printenv'])
	} catch {
		return null
	}
	const values = new Map<string, string>()
	for (const line of printed.split('\n')) {
		const [name, ...rest] = line.split('=')
		if (name !== undefined && name !== '') values.set(name, rest.join('='))
	}
	return values
}

// waitForAuthEnv waits until the auth pod serving the next request has the
// magic link subject it should: the reconciler picks a change up within
// seconds and the operator rolls the Deployment.
async function waitForAuthEnv(wantSubject: string, timeoutMs = 120000): Promise<Map<string, string>> {
	const deadline = Date.now() + timeoutMs
	let last = 'nothing read yet'
	while (Date.now() < deadline) {
		const env = authEnv()
		const got = env?.get('GOTRUE_MAILER_SUBJECTS_MAGIC_LINK')
		last = env === null ? 'a rollout in flight' : `GOTRUE_MAILER_SUBJECTS_MAGIC_LINK=${got ?? '(unset)'}`
		if (env !== null && got === wantSubject) return env
		await sleep(3000)
	}
	throw new Error(`the auth pod did not get the mail settings within ${timeoutMs / 1000}s; last seen: ${last}`)
}

// confirmedUser makes a user whose address is confirmed, so a magic link to it
// is the magic link mail and not the sign-up confirmation.
async function confirmedUser(): Promise<string> {
	const email = `e2e-auth-mail-${Date.now()}-${randomUUID().slice(0, 8)}@example.com`
	const admin = createClient(projectUrl, secretKey, { auth: { persistSession: false, autoRefreshToken: false } })
	const { error } = await admin.auth.admin.createUser({ email, email_confirm: true })
	if (error !== null) throw new Error(`create the user ${email}: ${error.message}`)
	return email
}

// magicLinkMail asks a magic link for a confirmed user and reads the mail it
// gets in Mailpit, sender, subject and body.
async function magicLinkMail(): Promise<Mail> {
	const email = await confirmedUser()
	const client = createClient(projectUrl, publishableKey, { auth: { persistSession: false, autoRefreshToken: false } })
	let requested = false
	for (let attempt = 1; attempt <= 10 && !requested; attempt++) {
		const { error } = await client.auth.signInWithOtp({ email, options: { shouldCreateUser: false } })
		if (error === null) {
			requested = true
			break
		}
		const status = error.status ?? 0
		if (status !== 429 && status !== 503) throw new Error(`magic link for ${email}: ${status} ${error.message}`)
		await sleep(1200)
	}
	if (!requested) throw new Error(`magic link for ${email}: the project kept refusing with 429 or 503`)

	const mailpit = target().mailpitApi
	const deadline = Date.now() + 30000
	while (Date.now() < deadline) {
		const listed = (await (await fetch(`${mailpit}/messages`)).json()) as { messages?: { ID: string; To?: { Address: string }[] }[] }
		const found = (listed.messages ?? []).find((message) => message.To?.[0]?.Address === email)
		if (found !== undefined) {
			const body = (await (await fetch(`${mailpit}/message/${found.ID}`)).json()) as {
				From: { Name: string; Address: string }
				Subject: string
				HTML?: string
			}
			const html = body.HTML ?? ''
			const link = /href="([^"]+)"/.exec(html)?.[1]?.replaceAll('&amp;', '&') ?? ''
			return { from: body.From, subject: body.Subject, html, link }
		}
		await sleep(500)
	}
	throw new Error(`no mail to ${email} in Mailpit within 30s`)
}

// signsIn follows the link the way a browser would and says whether GoTrue
// handed back a session.
async function signsIn(link: string): Promise<boolean> {
	assert.notEqual(link, '', 'the mail has no link')
	const response = await fetch(target().hostUrl(link), { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	return response.status === 303 && /[#&]access_token=/.test(response.headers.get('location') ?? '')
}

test('a project with no mail of its own answers null and sends the platform’s mail in its name', async () => {
	const config = await readConfig()
	for (const name of Object.keys(cleared)) {
		assert.equal(config[name], null, `${name} is ${JSON.stringify(config[name])} before anything was set`)
	}
	theDefault = await magicLinkMail()
	assert.ok(!theDefault.html.includes(marker), 'the default mail already carries the marker')
	assert.equal(theDefault.from.Name, projectName, `the default mail came from the name ${theDefault.from.Name}`)
	assert.equal(theDefault.subject, defaultSubject, `the default subject is ${theDefault.subject}`)
	assert.match(theDefault.html, new RegExp(`<h1[^>]*>${projectName}</h1>`), 'the default mail does not have the project’s name as its heading')
	assert.ok(theDefault.html.includes('work once, for 24 hours.'), 'the default mail does not say how long the link works')
	assert.ok(await signsIn(theDefault.link), 'the default magic link does not sign in')
})

test('a template that does not parse is refused with the parse error, and nothing changes', async () => {
	const before = await readConfig()
	const refused = await patchConfig({ mailer_templates_magic_link_content: '<a href="{{ .ConfirmationURL }">x</a>' })
	assert.equal(refused.status, 400, `a broken template answered ${refused.status}: ${JSON.stringify(refused.body)}`)
	const message = String(refused.body?.message ?? '')
	assert.match(message, /mailer_templates_magic_link_content is not a template GoTrue can parse: .+/, `the refusal is ${message}`)
	assert.deepEqual(await readConfig(), before, 'a refused template changed the settings')
})

test('the sender, the subject and the template reach the mail, with a link that signs in', async () => {
	changed = true
	const patched = await patchConfig({
		smtp_admin_email: sender,
		smtp_sender_name: senderName,
		mailer_subjects_magic_link: subject,
		mailer_templates_magic_link_content: template,
	})
	assert.equal(patched.status, 200, `PATCH answered ${patched.status}: ${JSON.stringify(patched.body)}`)
	assert.equal(patched.body.mailer_templates_magic_link_content, template, 'the PATCH answer is not the template')
	const config = await readConfig()
	assert.equal(config.smtp_admin_email, sender)
	assert.equal(config.mailer_subjects_magic_link, subject)

	// The template is a URL on the platform's internal port, not the HTML.
	const env = await waitForAuthEnv(subject)
	assert.equal(env.get('GOTRUE_SMTP_ADMIN_EMAIL'), sender)
	assert.match(env.get('GOTRUE_MAILER_TEMPLATES_MAGIC_LINK') ?? '', /^http:\/\/sibilla-api\.[a-z-]+\.svc:8081\/mail-templates\//)

	const mail = await magicLinkMail()
	assert.equal(mail.from.Address, sender, `the mail came from ${mail.from.Address}`)
	assert.equal(mail.from.Name, senderName, `the mail came from the name ${mail.from.Name}`)
	assert.equal(mail.subject, subject, `the subject is ${mail.subject}`)
	assert.ok(mail.html.includes(`<h2>${marker}</h2>`), `the mail is not the template: ${mail.html.slice(0, 300)}`)
	assert.ok(await signsIn(mail.link), `the link in the project's own mail does not sign in: ${mail.link}`)
})

test('cleared, the next mail is the platform’s default again', async () => {
	const answer = await patchConfig(cleared)
	assert.equal(answer.status, 200, `clearing answered ${answer.status}: ${JSON.stringify(answer.body)}`)
	changed = false
	const env = await waitForAuthEnv(defaultSubject)
	assert.match(env.get('GOTRUE_MAILER_TEMPLATES_MAGIC_LINK') ?? '', /^http:\/\/sibilla-api\.[a-z-]+\.svc:8081\/mail-templates\//)

	const mail = await magicLinkMail()
	assert.ok(theDefault !== null, 'the default mail was never read')
	assert.deepEqual(mail.from, theDefault.from, 'the cleared sender is not the platform’s')
	assert.equal(mail.subject, theDefault.subject, 'the cleared subject is not the platform’s')
	assert.ok(!mail.html.includes(marker), 'the cleared template is still sent')
	assert.ok(await signsIn(mail.link), 'the default magic link does not sign in')
})

after(async () => {
	if (!changed) return
	const answer = await patchConfig(cleared)
	if (answer.status !== 200) throw new Error(`clearing the mail settings answered ${answer.status}: ${JSON.stringify(answer.body)}`)
	await waitForAuthEnv(defaultSubject)
})
