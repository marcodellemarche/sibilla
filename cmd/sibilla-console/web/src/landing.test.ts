// Where signing in lands: a page of this application, and nothing else.

import assert from 'node:assert/strict'
import test from 'node:test'
import { landingPath } from './landing.ts'

const ref = 'kxwqnbrmtzvphlgdacfe'

test('a page of the application is where the person was going', () => {
	assert.equal(landingPath('/projects'), '/projects')
	assert.equal(landingPath(`/projects/${ref}`), `/projects/${ref}`)
	assert.equal(landingPath(`/projects/${ref}/site`), `/projects/${ref}/site`)
	assert.equal(landingPath(`/projects/${ref}/settings`), `/projects/${ref}/settings`)
	for (const page of ['database', 'database/sql', 'database/policies', 'authentication', 'mail', 'storage', 'functions', 'realtime']) {
		assert.equal(landingPath(`/projects/${ref}/${page}`), `/projects/${ref}/${page}`)
	}
})

test('the access tokens page is one of the pages a sign-in can land on', () => {
	assert.equal(landingPath('/access-tokens'), '/access-tokens')
})

test('a page with a query keeps it', () => {
	assert.equal(landingPath(`/projects/${ref}/site?x=1`), `/projects/${ref}/site?x=1`)
})

test('no next at all lands on the project list', () => {
	assert.equal(landingPath(null), '/projects')
	assert.equal(landingPath(undefined), '/projects')
	assert.equal(landingPath(''), '/projects')
})

test('another host is refused, however it is written', () => {
	for (const next of [
		'https://evil.example/projects',
		'//evil.example/projects',
		'/\\evil.example/projects',
		'\\\\evil.example',
		'evil.example/projects',
		'javascript:alert(1)',
		'/projects\\..\\evil',
	]) {
		assert.equal(landingPath(next), '/projects', `${next} was accepted`)
	}
})

test('a path that is not a page of the application is refused', () => {
	for (const next of [
		'/',
		'/sign-in',
		'/organizations',
		'/api/v1/projects',
		'/_console/session',
		'/static/tokens.css',
		'/assets/index.js',
		'/projects/notaref',
		`/projects/${ref}/nothing`,
		`/projects/${ref}/database/nothing`,
		`/projects/${ref}/site/rollback`,
	]) {
		assert.equal(landingPath(next), '/projects', `${next} was accepted`)
	}
})

test('an escape or a backslash anywhere is refused', () => {
	assert.equal(landingPath(`/projects/${ref}%2f..%2f`), '/projects')
	assert.equal(landingPath('/projects/%2e%2e'), '/projects')
	assert.equal(landingPath(`/projects/${ref}\\x`), '/projects')
})

test('every page of the console is one the sign-in can land on', () => {
	for (const path of ['/projects', `/projects/${ref}`, `/projects/${ref}/site`, `/projects/${ref}/settings`, '/access-tokens']) {
		assert.equal(landingPath(path), path, `${path} is not a page of the console`)
	}
})
