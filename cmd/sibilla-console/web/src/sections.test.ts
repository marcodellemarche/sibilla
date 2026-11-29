// The project's menu: what each entry is called, where it goes, and that a
// backend entry is a page of the application with Studio inside it.

import assert from 'node:assert/strict'
import test from 'node:test'
import { menu, menuFor, pagePath, switchedPath } from './sections.ts'
import { studioViews } from './studio.ts'

const everySection = () => menu.flatMap((group) => group.sections)

const ref = 'kxwqnbrmtzvphlgdacfe'

test('the menu is the mockups: App, Backend and Project, in that order', () => {
	assert.deepEqual(
		menu.map((group) => group.label),
		['App', 'Backend', 'Project'],
	)
	assert.deepEqual(
		menu[0]?.sections.map((section) => section.label),
		['Overview', 'Site'],
	)
	assert.deepEqual(
		menu[1]?.sections.map((section) => section.label),
		['Database', 'Authentication', 'Mail', 'Storage', 'Functions', 'Realtime'],
	)
	assert.deepEqual(
		menu[2]?.sections.map((section) => section.label),
		['Settings'],
	)
})

test('a project with no backend has App and Project only, and one losing it keeps the Backend group', () => {
	assert.deepEqual(
		menuFor('INACTIVE').flatMap((group) => group.sections.map((section) => section.label)),
		['Overview', 'Site', 'Settings'],
	)
	for (const status of ['ACTIVE_HEALTHY', 'COMING_UP', 'PAUSING', '']) {
		assert.deepEqual(menuFor(status), menu, `${status} lost the Backend group`)
	}
})

test('Settings is a page of the application, and the only entry of its group', () => {
	const settings = menu[2]?.sections[0]
	assert.ok(settings !== undefined)
	assert.equal(settings.kind, 'page')
	assert.equal(pagePath(ref, settings), `/projects/${ref}/settings`)
})

test('Mail and Functions are pages of our own, not Studio', () => {
	for (const label of ['Mail', 'Functions']) {
		const section = everySection().find((one) => one.label === label)
		assert.ok(section !== undefined)
		assert.equal(section.kind, 'page', `${label} is a Studio frame`)
		assert.equal(pagePath(ref, section), `/projects/${ref}/${label.toLowerCase()}`)
	}
})

test('every Studio entry is a page of the application', () => {
	const paths = new Set(studioViews.map((view) => view.path))
	for (const section of everySection()) {
		if (section.kind !== 'studio') continue
		assert.ok(paths.has(section.slug), `${section.label} goes to ${section.slug}, which is no page`)
	}
})

test('the backend entries are the server’s section names', () => {
	// A ticket is asked for by name and the server knows these and no others, so
	// a name that is not one of them would be a 400 on the page it opens.
	const server = new Set(['database', 'sql', 'policies', 'users', 'storage', 'functions', 'realtime'])
	for (const section of everySection()) {
		if (section.kind !== 'studio') continue
		const view = studioViews.find((one) => one.path === section.slug)
		assert.ok(view !== undefined, `${section.label} has no view`)
		assert.ok(server.has(view.section), `${section.label} asks for ${view.section}, which the server does not know`)
	}
})

test('an entry of the application is a route of the router', () => {
	const [overview, site, database] = everySection()
	assert.ok(overview !== undefined && site !== undefined && database !== undefined)
	assert.equal(overview.kind, 'page')
	assert.equal(pagePath(ref, overview), `/projects/${ref}`)
	assert.equal(site.kind, 'page')
	assert.equal(pagePath(ref, site), `/projects/${ref}/site`)
	assert.equal(database.kind, 'studio')
	assert.equal(pagePath(ref, database), `/projects/${ref}/database`)
})

test('switching project keeps the page, and only the ref changes', () => {
	const other = 'pmvbcrkztlqshdawgxfe'
	assert.equal(switchedPath(`/projects/${ref}`, ref, other), `/projects/${other}`)
	assert.equal(switchedPath(`/projects/${ref}/settings`, ref, other), `/projects/${other}/settings`)
	assert.equal(switchedPath(`/projects/${ref}/database/sql`, ref, other), `/projects/${other}/database/sql`)
	assert.equal(switchedPath('/access-tokens', ref, other), `/projects/${other}`)
})
