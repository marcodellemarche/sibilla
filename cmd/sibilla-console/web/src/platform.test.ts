// The platform's addresses and the commands that carry one, from the address
// the server answered: the app never invents a domain of its own.

import assert from 'node:assert/strict'
import test from 'node:test'
import { commands, loginCommand, projectURL, siteURL } from './platform.ts'

const ref = 'kxwqnbrmtzvphlgdacfe'

test('a project answers on its own subdomain, with the port the platform has', () => {
	assert.equal(projectURL('https://sibilla.localhost:18443', ref), `https://${ref}.sibilla.localhost:18443`)
	assert.equal(projectURL('https://sibilla.example.com', ref), `https://${ref}.sibilla.example.com`)
})

test('a site answers on site.<domain>', () => {
	assert.equal(siteURL('https://sibilla.localhost:18443', ref), `https://${ref}.site.sibilla.localhost:18443`)
	assert.equal(siteURL('https://sibilla.example.com', ref), `https://${ref}.site.sibilla.example.com`)
})

test('the commands name the real platform address and the real ref', () => {
	assert.equal(loginCommand('https://sibilla.example.com'), 'sibilla login --address https://sibilla.example.com')
	assert.deepEqual(commands('https://sibilla.example.com', ref), [
		'sibilla login --address https://sibilla.example.com',
		`sibilla link ${ref}`,
		'sibilla deploy ./dist',
	])
})
