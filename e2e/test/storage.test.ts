// Storage: a user uploads a file under its own prefix and gets the same bytes
// back, and the other user cannot download it.

import assert from 'node:assert/strict'
import test from 'node:test'
import { randomUUID } from 'node:crypto'
import { bucket, signInWithMagicLink } from '../src/clients.ts'

test('a user round-trips a file under its own prefix and the other user cannot read it', async () => {
	const first = await signInWithMagicLink('storage-a')
	const second = await signInWithMagicLink('storage-b')

	const content = `file of ${first.email} ${randomUUID()}`
	const path = `${first.id}/${randomUUID()}.txt`

	const upload = await first.client.storage.from(bucket).upload(path, content, { contentType: 'text/plain' })
	assert.equal(upload.error, null, `uploading ${path} failed: ${upload.error?.message}`)

	const download = await first.client.storage.from(bucket).download(path)
	assert.equal(download.error, null, `downloading its own ${path} failed: ${download.error?.message}`)
	const downloaded = await download.data?.text()
	assert.equal(downloaded, content, `the bytes came back changed: got ${JSON.stringify(downloaded)}`)

	const foreign = await second.client.storage.from(bucket).download(path)
	assert.notEqual(foreign.error, null, `the other user downloaded ${path}, which belongs to ${first.email}`)
	assert.equal(foreign.data, null)
})
