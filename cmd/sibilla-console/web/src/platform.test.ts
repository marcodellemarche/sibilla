// The platform's addresses and the commands that carry one, from the address
// the server answered: the app never invents a domain of its own.

import assert from 'node:assert/strict'
import test from 'node:test'
import { commands, loginCommand, projectURL } from './platform.ts'

const ref = 'kxwqnbrmtzvphlgdacfe'

test('a project answers on its own subdomain, with the port the platform has', () => {
	assert.equal(projectURL('https://sibilla.localhost:18443', ref), `https://${ref}.sibilla.localhost:18443`)
	assert.equal(projectURL('https://sibilla.example.com', ref), `https://${ref}.sibilla.example.com`)
})

test('the login command names the real platform address', () => {
	assert.equal(loginCommand('https://sibilla.example.com'), 'sibilla login --address https://sibilla.example.com')
})

test('a project’s commands name the real ref, and the remote a push needs', () => {
	assert.deepEqual(commands(ref), [`sibilla link ${ref}`, 'sibilla db push --remote', 'sibilla deploy ./dist'])
})
