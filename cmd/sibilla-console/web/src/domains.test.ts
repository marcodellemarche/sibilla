import assert from 'node:assert/strict'
import test from 'node:test'
import type { Domain } from './api.ts'
import { dnsRecord, hostProblem, normalHost, signInAddress, stateLine } from './domains.ts'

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

test('the record reads the way a DNS form asks for it', () => {
	assert.equal(dnsRecord(aDomain('waiting')), 'app.example.com CNAME kxwqnbrmtzvphlgdacfe.site.sibilla.example')
})

test('a ready domain signs in from its whole address', () => {
	assert.equal(signInAddress(aDomain('ready')), 'https://app.example.com/**')
})

test('the state line is cert-manager’s reason, and nothing once ready', () => {
	assert.equal(stateLine(aDomain('ready', 'ignored')), null)
	assert.equal(stateLine(aDomain('waiting', 'no such host')), 'no such host')
	assert.equal(stateLine(aDomain('waiting')), 'waiting for the DNS record and the certificate')
	assert.equal(stateLine(aDomain('failed')), 'the certificate could not be issued')
})
