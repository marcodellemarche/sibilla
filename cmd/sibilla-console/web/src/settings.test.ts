// The Settings page's rules: the sign-in addresses as a person writes them and
// as the API keeps them, and which fields a save has to send.

import assert from 'node:assert/strict'
import test from 'node:test'
import { allowListLines, allowListString, changedFields, fieldsOf, hasChanges } from './settings.ts'

const saved = { site_url: 'https://notes.site.example', uri_allow_list: 'https://notes.site.example/**,http://localhost:5173/**' }

test('the API’s one string is one address per line, in its order', () => {
	assert.equal(allowListLines(saved.uri_allow_list), 'https://notes.site.example/**\nhttp://localhost:5173/**')
	// The API's own shape: trimmed, with the empty entries dropped.
	assert.equal(allowListLines(' https://a.example , ,https://b.example '), 'https://a.example\nhttps://b.example')
	assert.equal(allowListLines(''), '')
})

test('the lines a person wrote are the API’s one string again', () => {
	assert.equal(allowListString('https://notes.site.example/**\nhttp://localhost:5173/**'), saved.uri_allow_list)
	assert.equal(allowListString('  https://a.example  \n\n https://b.example \n'), 'https://a.example,https://b.example')
	assert.equal(allowListString(''), '')
})

test('the round trip is the same settings', () => {
	for (const list of [saved.uri_allow_list, '', 'https://a.example', ' https://a.example ,https://b.example/** ']) {
		assert.equal(allowListString(allowListLines(list)), allowListString(list), `${JSON.stringify(list)} does not come back`)
	}
})

test('the fields a person reads are the API’s answer, the list one per line', () => {
	assert.deepEqual(fieldsOf(saved), { siteURL: saved.site_url, allowList: allowListLines(saved.uri_allow_list) })
})

test('a save sends only the field that changed', () => {
	const fields = fieldsOf(saved)
	assert.deepEqual(changedFields(saved, fields), {}, 'nothing changed, and a save would send something')

	assert.deepEqual(changedFields(saved, { ...fields, siteURL: 'https://app.example.test' }), {
		site_url: 'https://app.example.test',
	})

	assert.deepEqual(changedFields(saved, { ...fields, allowList: 'https://app.example.test/**' }), {
		uri_allow_list: 'https://app.example.test/**',
	})

	assert.deepEqual(
		changedFields(saved, { siteURL: 'https://app.example.test', allowList: 'https://app.example.test/**\nhttp://localhost:5173/**' }),
		{ site_url: 'https://app.example.test', uri_allow_list: 'https://app.example.test/**,http://localhost:5173/**' },
	)
})

test('what a person typed is compared as the API would keep it', () => {
	// The same addresses written differently are not a change: spaces around a
	// line, an empty line at the end, and a list written on one line.
	for (const allowList of [
		' https://notes.site.example/** \n http://localhost:5173/** \n',
		'https://notes.site.example/**\n\nhttp://localhost:5173/**',
		'https://notes.site.example/**, http://localhost:5173/**',
	]) {
		assert.deepEqual(
			changedFields(saved, { siteURL: ` ${saved.site_url} `, allowList }),
			{},
			`${JSON.stringify(allowList)} reads as a change`,
		)
	}
	// Removing an address is a change, and so is emptying the list.
	assert.deepEqual(changedFields(saved, { siteURL: saved.site_url, allowList: 'https://notes.site.example/**' }), {
		uri_allow_list: 'https://notes.site.example/**',
	})
	assert.deepEqual(changedFields(saved, { siteURL: saved.site_url, allowList: '' }), { uri_allow_list: '' })
})

test('a save is off when nothing changed', () => {
	assert.equal(hasChanges(saved, fieldsOf(saved)), false)
	assert.equal(hasChanges(saved, { ...fieldsOf(saved), siteURL: 'https://app.example.test' }), true)
	assert.equal(hasChanges(saved, { ...fieldsOf(saved), allowList: '' }), true)
})
