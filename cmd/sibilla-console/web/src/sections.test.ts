// The project's menu: what each entry is called, where it goes, and that a
// backend entry hands the browser to the server's Studio route.

import assert from 'node:assert/strict'
import test from 'node:test'
import { menu, pagePath, studioPath } from './sections.ts'

const everySection = () => menu.flatMap((group) => group.sections)

const ref = 'kxwqnbrmtzvphlgdacfe'

test('the menu is the mockups: App and Backend, in that order', () => {
	assert.deepEqual(
		menu.map((group) => group.label),
		['App', 'Backend'],
	)
	assert.deepEqual(
		menu[0]?.sections.map((section) => section.label),
		['Overview', 'Site'],
	)
	assert.deepEqual(
		menu[1]?.sections.map((section) => section.label),
		['Database', 'Authentication', 'Storage', 'Functions', 'Realtime'],
	)
})

test('the backend entries are the server’s section names', () => {
	// The hand-off takes these names and nothing else: the application keeps no
	// Studio path of its own, so a name that is not one of the server's is a 400.
	const server = new Set(['database', 'sql', 'policies', 'users', 'storage', 'functions', 'realtime'])
	for (const section of everySection()) {
		if (section.kind !== 'studio') continue
		assert.ok(server.has(section.slug), `${section.label} asks for ${section.slug}, which the server does not know`)
	}
})

test('an entry of ours is a page of the application, a backend one the server’s route', () => {
	const [overview, site, database] = everySection()
	assert.ok(overview !== undefined && site !== undefined && database !== undefined)
	assert.equal(overview.kind, 'overview')
	assert.equal(pagePath(ref, overview), `/projects/${ref}`)
	assert.equal(site.kind, 'server')
	assert.equal(pagePath(ref, site), `/projects/${ref}/site`)
	assert.equal(database.kind, 'studio')
	assert.equal(studioPath(ref, database), `/projects/${ref}/studio?section=database`)
})
