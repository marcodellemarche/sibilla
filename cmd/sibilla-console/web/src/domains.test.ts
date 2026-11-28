import assert from 'node:assert/strict'
import test from 'node:test'
import type { Domain } from './api.ts'
import { hostProblem, normalHost, reasonOf } from './domains.ts'

function aDomain(state: Domain['state'], reason = ''): Domain {
	return {
		host: 'app.example.com',
		url: 'https://app.example.com',
		state,
		reason,
		created_at: '2026-11-27T10:00:00Z',
		dns: { type: 'CNAME', name: 'app.example.com', value: 'kxwqnbrmtzvphlgdacfe.site.sibilla.example' },
	}
}

test('a host is sent the way the API keeps it', () => {
	assert.equal(normalHost('  App.Example.COM. '), 'app.example.com')
})

test('a pasted address is caught before it is sent, and the rest is the API’s to judge', () => {
	assert.match(hostProblem('https://app.example.com') ?? '', /without https/)
	assert.match(hostProblem('app.example.com/x') ?? '', /without https/)
	assert.match(hostProblem('app.example.com:8443') ?? '', /without a port/)
	assert.equal(hostProblem('app.example.com'), null)
	assert.equal(hostProblem('*.example.com'), null)
	assert.equal(hostProblem(''), null)
})

test('the reason is cert-manager’s, and nothing once ready or when it gave none', () => {
	assert.equal(reasonOf(aDomain('ready', 'ignored')), null)
	assert.equal(reasonOf(aDomain('waiting', 'no such host')), 'no such host')
	assert.equal(reasonOf(aDomain('waiting')), null)
	assert.equal(reasonOf(aDomain('failed', 'rate limited')), 'rate limited')
})
