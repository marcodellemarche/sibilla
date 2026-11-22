// Asymmetric signing end to end: the public JWKS, the platform's signing-key
// routes, tokens signed with the project's ES256 key, what the two opaque keys
// may do, and a forged token refused everywhere.

import assert from 'node:assert/strict'
import test from 'node:test'
import { createClient } from '@supabase/supabase-js'
import { createSign, generateKeyPairSync, KeyObject } from 'node:crypto'
import { sleep, signInWithMagicLink } from '../src/clients.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'
import { apiKeys, apiRequest, deployVerifyJwtFunction, signingKeys, type SigningKeyRow } from '../src/keys.ts'

type JWK = {
	kty?: string
	crv?: string
	x?: string
	y?: string
	kid?: string
	alg?: string
	use?: string
	key_ops?: string[]
}

// jwks fetches the project's public JWKS the way any client would: no apikey,
// no Authorization. The raw document comes back too, so a test can grep it.
async function jwks(): Promise<{ status: number; body: unknown; raw: string }> {
	const { projectUrl } = suiteContext()
	const response = await fetch(`${projectUrl}/auth/v1/.well-known/jwks.json`, {
		signal: AbortSignal.timeout(30000),
	})
	const raw = await response.text()
	let body: unknown = null
	try {
		body = JSON.parse(raw)
	} catch {
		body = null
	}
	return { status: response.status, body, raw }
}

// jwksKeysOf reads the JWKS document and returns its one key, with the count
// checked first so a change of document shape is an assertion, not a crash.
async function jwksKeysOf(): Promise<JWK> {
	const document = (await jwks()).body as { keys?: JWK[] }
	const keys = document.keys ?? []
	assert.equal(keys.length, 1, `the JWKS holds ${keys.length} keys`)
	const key = keys[0]
	assert.ok(key !== undefined, 'the JWKS holds no key')
	return key
}

test('the public JWKS is public and holds only the ES256 public key', async () => {
	const got = await jwks()
	assert.equal(got.status, 200, `the JWKS route answered ${got.status}`)
	assert.ok(!got.raw.includes('"d"'), `the JWKS document carries a d member: ${got.raw}`)
	assert.ok(!got.raw.includes('"k"'), `the JWKS document carries a k member: ${got.raw}`)

	const key = await jwksKeysOf()
	assert.equal(key.kty, 'EC', `the JWKS key is a ${key.kty}`)
	assert.equal(key.alg, 'ES256', `the JWKS key signs with ${key.alg}`)
	assert.ok(key.kid !== undefined && key.kid.length > 0, 'the JWKS key has no kid')
	assert.equal(key.crv, 'P-256')
	assert.ok(key.x !== undefined && key.y !== undefined, 'the JWKS key has no coordinates')

	// Fetched with no credentials again, to pin that the document is public.
	const again = await fetch(`${suiteContext().projectUrl}/auth/v1/.well-known/jwks.json`, { method: 'GET' })
	assert.equal(again.status, 200, `a second no-credentials fetch answered ${again.status}`)
})

test('the signing-keys routes answer the ES256 key in use and the HS256 one previously used', async () => {
	const { projectRef } = suiteContext()
	const keys = await signingKeys()
	assert.equal(keys.length, 2, `the platform answers ${keys.length} signing keys: ${JSON.stringify(keys)}`)
	const inUse = keys[0]
	const previous = keys[1]
	assert.ok(inUse !== undefined && previous !== undefined, 'the signing-keys list is empty')
	assert.equal(inUse.status, 'in_use', `the first key is ${inUse.status}`)
	assert.equal(inUse.algorithm, 'ES256')
	assert.equal(previous.status, 'previously_used', `the second key is ${previous.status}`)
	assert.equal(previous.algorithm, 'HS256')
	assert.equal(previous.public_jwk, null, 'the HS256 key answers a public JWK')

	// The in-use public JWK is the same key the public JWKS serves.
	const jwksKey = await jwksKeysOf()
	assert.equal(inUse.public_jwk?.kid, jwksKey.kid, 'the platform and the project answer different kids')
	assert.equal(inUse.public_jwk?.x, jwksKey.x, 'the platform and the project answer different x')
	assert.equal(inUse.public_jwk?.y, jwksKey.y, 'the platform and the project answer different y')
	const serialized = JSON.stringify(keys)
	assert.ok(!serialized.includes('"d"'), `a signing-key answer carries a d member: ${serialized}`)
	assert.ok(!serialized.includes('"k"'), `a signing-key answer carries a k member: ${serialized}`)

	// {id} answers the list's own entry, legacy the HS256 one, an unknown id 404.
	for (const key of keys) {
		const one = await apiRequest(`/v1/projects/${projectRef}/config/auth/signing-keys/${key.id}`)
		assert.equal(one.status, 200, `signing-keys/{id} answered ${one.status}`)
		const body = (await one.json()) as SigningKeyRow
		assert.deepEqual(body, key, `signing-keys/{id} answered ${JSON.stringify(body)}, want the list's ${JSON.stringify(key)}`)
	}
	const legacy = await apiRequest(`/v1/projects/${projectRef}/config/auth/signing-keys/legacy`)
	assert.equal(legacy.status, 200, `signing-keys/legacy answered ${legacy.status}`)
	assert.deepEqual(await legacy.json(), previous, 'signing-keys/legacy is not the HS256 entry')
	const unknown = await apiRequest(`/v1/projects/${projectRef}/config/auth/signing-keys/${crypto.randomUUID()}`)
	assert.equal(unknown.status, 404, `an unknown signing-key id answered ${unknown.status}`)

	// Another organization's user gets 404 on all three.
	const outsider = target().bootstrapUser({
		email: `keys-outsider-${Date.now()}@${target().domain}`,
		orgSlug: 'keys-outsider',
		orgName: 'Keys Outsider',
	})
	for (const path of ['', `/${inUse.id}`, '/legacy']) {
		const refused = await apiRequest(`/v1/projects/${projectRef}/config/auth/signing-keys${path}`, outsider)
		assert.equal(refused.status, 404, `an outsider on ${path || 'the list'} got ${refused.status}`)
	}
})

// signES256 signs a JWT with an ECDSA P-256 key, the same claims GoTrue puts
// in its tokens, in the same shape: base64url members joined by dots, and the
// signature as the raw R||S pair the ES256 JWS format wants.
function signES256(privateKey: KeyObject, claims: Record<string, unknown>, kid: string): string {
	const header = { alg: 'ES256', typ: 'JWT', kid }
	const encode = (value: unknown): string =>
		Buffer.from(JSON.stringify(value)).toString('base64url')
	const unsigned = `${encode(header)}.${encode(claims)}`
	// createSign answers the ASN.1 DER wrapping (a SEQUENCE of two INTEGERs);
	// the JWS signature is the two 32-byte halves, each left-padded.
	const der = createSign('SHA256').update(unsigned).sign(privateKey)
	const raw = Buffer.alloc(64)
	let at = 2 // past the SEQUENCE tag and length
	for (const half of [0, 1]) {
		at += 1 // the INTEGER tag
		let length = der[at] ?? 0
		at += 1
		if (length > 32) {
			// a leading zero byte kept the integer positive
			at += 1
			length -= 1
		}
		der.copy(raw, half * 32 + (32 - length), at, at + length)
		at += length
	}
	return `${unsigned}.${raw.toString('base64url')}`
}

// verifyWithJwks proves a token with the project's own JWKS key, the way any
// client would: WebCrypto, ECDSA P-256 with SHA-256.
async function verifyWithJwks(token: string): Promise<void> {
	const jwksKey = await jwksKeysOf()
	assert.ok(jwksKey.x !== undefined && jwksKey.y !== undefined)

	const key = await crypto.subtle.importKey(
		'jwk',
		{ kty: 'EC', crv: 'P-256', x: jwksKey.x, y: jwksKey.y, ext: true, key_ops: ['verify'] },
		{ name: 'ECDSA', namedCurve: 'P-256' },
		false,
		['verify'],
	)
	const [header, payload, signature] = token.split('.') as [string, string, string]
	const verified = await crypto.subtle.verify(
		{ name: 'ECDSA', hash: 'SHA-256' },
		key,
		Buffer.from(signature, 'base64url'),
		Buffer.from(`${header}.${payload}`),
	)
	assert.ok(verified, `the token does not verify against the project's JWKS`)
}

test('a signed-in user gets an ES256 token that verifies with the public JWKS', async () => {
	const user = await signInWithMagicLink('keys-a')
	const { data: session } = await user.client.auth.getSession()
	const accessToken = session?.session?.access_token
	assert.ok(accessToken !== undefined, 'the session has no access token')

	const [header] = accessToken.split('.') as [string, string, string]
	const decodedHeader = JSON.parse(Buffer.from(header, 'base64url').toString()) as { alg?: string; kid?: string }
	assert.equal(decodedHeader.alg, 'ES256', `the token's alg is ${decodedHeader.alg}`)
	const jwksKey = await jwksKeysOf()
	assert.equal(decodedHeader.kid, jwksKey.kid, `the token's kid is not the JWKS key's`)

	await verifyWithJwks(accessToken)

	const { data: claims, error } = await user.client.auth.getClaims()
	assert.equal(error, null, `getClaims failed: ${error?.message ?? JSON.stringify(error)}`)
	assert.equal(claims?.claims.sub, user.id, `getClaims returned ${claims?.claims.sub}, want the user's sub`)
})

test('the secret key acts as service_role and the publishable key does not', async () => {
	const { projectUrl, publishableKey, secretKey } = suiteContext()

	// A user of the project writes a row as itself, so the RLS table has
	// something the service role must see and nobody else may.
	const writer = await signInWithMagicLink('keys-admin')
	const body = `a note written for the keys test`
	const inserted = await writer.client.from('notes').insert({ body })
	assert.equal(inserted.error, null, `writing the note failed: ${inserted.error?.message}`)

	const secret = createClient(projectUrl, secretKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
	const { data: users, error: listError } = await secret.auth.admin.listUsers()
	assert.equal(listError, null, `auth.admin.listUsers() with the secret key failed: ${listError?.message}`)
	assert.ok((users?.users?.length ?? 0) >= 1, 'the secret key lists no user')

	const rows = await secret.from('notes').select('id, owner, body')
	assert.equal(rows.error, null, `the secret key cannot read notes: ${rows.error?.message}`)
	const bodies = (rows.data ?? []).map((row) => row.body as string)
	assert.ok(
		bodies.some((entry) => entry === body),
		'the secret key reads every row of the RLS table, and the row is not among them',
	)

	// The publishable key is refused on the admin route and reads nothing.
	const publishable = createClient(projectUrl, publishableKey, {
		auth: { persistSession: false, autoRefreshToken: false },
	})
	const refused = await publishable.auth.admin.listUsers()
	const status = refused.error?.status ?? 0
	assert.ok(
		status === 401 || status === 403,
		`auth.admin.listUsers() with the publishable key was not refused: status ${status}, ${refused.error?.message}`,
	)
	const read = await publishable.from('notes').select('id, owner, body')
	assert.equal(read.error, null, `the publishable select failed instead of returning nothing: ${read.error?.message}`)
	assert.deepEqual(read.data ?? [], [], `the publishable key read ${(read.data ?? []).length} row(s)`)
})

test('a forged ES256 token is refused by the API, by auth and by a verify_jwt function', async () => {
	const { projectUrl, publishableKey } = suiteContext()

	// The token a user really got, whose claims the forged one copies.
	const user = await signInWithMagicLink('keys-forged')
	const { data: session } = await user.client.auth.getSession()
	const accessToken = session?.session?.access_token
	assert.ok(accessToken !== undefined)
	const parts = accessToken.split('.')
	assert.equal(parts.length, 3, 'the access token is not a JWS')
	const payload = parts[1] ?? ''
	const claims = JSON.parse(Buffer.from(payload, 'base64url').toString()) as Record<string, unknown>
	const jwksKey = await jwksKeysOf()
	assert.ok(jwksKey.kid !== undefined)

	// A fresh P-256 key the project knows nothing about, with the real kid in
	// the header: a key that really signs is not a key the project accepts.
	const { privateKey } = generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
	const forged = signES256(privateKey, { ...claims, exp: Math.floor(Date.now() / 1000) + 3600 }, jwksKey.kid)

	const rest = await fetch(`${projectUrl}/rest/v1/notes`, {
		headers: { apikey: publishableKey, Authorization: `Bearer ${forged}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(rest.status, 401, `the forged token on /rest/v1/notes answered ${rest.status}`)

	const auth = await fetch(`${projectUrl}/auth/v1/user`, {
		headers: { apikey: publishableKey, Authorization: `Bearer ${forged}` },
		signal: AbortSignal.timeout(30000),
	})
	// GoTrue answers a signature it cannot verify with 403 bad_jwt, not 401.
	assert.equal(auth.status, 403, `the forged token on /auth/v1/user answered ${auth.status}, want GoTrue's 403`)
	const refusedByAuth = (await auth.json()) as { error_code?: string }
	assert.equal(refusedByAuth.error_code, 'bad_jwt', `the /auth/v1/user refusal is not the bad_jwt GoTrue answers`)

	// The same on a verify_jwt function, which the main service checks before
	// the request reaches the worker.
	await deployVerifyJwtFunction('keys-forged')
	let answered = false
	for (let attempt = 0; attempt < 30 && !answered; attempt++) {
		const real = await fetch(`${projectUrl}/functions/v1/withshared`, {
			headers: { Authorization: `Bearer ${accessToken}` },
			signal: AbortSignal.timeout(30000),
		})
		if (real.status === 200) {
			assert.match(await real.text(), /hello withshared/, 'the function answered something else')
			answered = true
			break
		}
		await sleep(1000)
	}
	assert.ok(answered, 'the signed-in user got no 200 from the verify_jwt function')

	const refused = await fetch(`${projectUrl}/functions/v1/withshared`, {
		headers: { apikey: publishableKey, Authorization: `Bearer ${forged}` },
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(refused.status, 401, `the forged token on the function answered ${refused.status}, want 401`)
})

test('api-keys/{id} answers the list entry, and an unknown id is 404', async () => {
	const { projectRef } = suiteContext()
	const list = await apiKeys()
	const byType = new Map(list.map((key) => [key.type, key]))
	const publishable = byType.get('publishable')
	const secret = byType.get('secret')
	assert.ok(publishable !== undefined && secret !== undefined, 'the list has no publishable or secret key')

	for (const want of [publishable, secret]) {
		const one = await apiRequest(`/v1/projects/${projectRef}/api-keys/${want.id}?reveal=true`)
		assert.equal(one.status, 200, `api-keys/{id} answered ${one.status}`)
		const body = (await one.json()) as typeof want
		assert.deepEqual(body, want, `api-keys/{id} answered ${JSON.stringify(body)}, want the list's ${JSON.stringify(want)}`)

		const hidden = await apiRequest(`/v1/projects/${projectRef}/api-keys/${want.id}`)
		const hiddenBody = (await hidden.json()) as typeof want
		assert.equal(hiddenBody.api_key, null, 'the one-key route reveals the value without reveal=true')
	}

	const unknown = await apiRequest(`/v1/projects/${projectRef}/api-keys/${crypto.randomUUID()}`)
	assert.equal(unknown.status, 404, `an unknown api-key id answered ${unknown.status}`)

	// The ids and prefixes that make the list answer by id.
	assert.match(publishable.id, /^[0-9a-f-]{36}$/, `the publishable id ${publishable.id} is not a UUID`)
	assert.equal(publishable.prefix, 'sb_publishable_')
	assert.equal(secret.prefix, 'sb_secret_')
	assert.equal(publishable.secret_jwt_template, undefined)
	assert.equal(secret.secret_jwt_template?.role, 'service_role')
	for (const key of list) {
		assert.ok(key.inserted_at !== null && key.updated_at !== null, `the ${key.type} key has no timestamps`)
	}
})
