// The project's menu: what each entry is called, where it goes, and that a
// backend entry is a Studio page and an app entry is ours.

import assert from 'node:assert/strict'
import test from 'node:test'
import { everySection, menu, pagePath, sectionFor, studioPath } from './sections.ts'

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

test('the app entries are pages of ours and the backend ones open Studio', () => {
	assert.equal(sectionFor('')?.kind, 'app')
	assert.equal(sectionFor('site')?.kind, 'server')
	assert.equal(studioPath(''), null)
	assert.equal(studioPath('site'), null)
	for (const slug of ['database', 'authentication', 'storage', 'functions', 'realtime']) {
		const path = studioPath(slug) ?? ''
		assert.ok(path !== '', `${slug} opens no Studio page`)
		assert.ok(path.startsWith('/project/default'), `${slug} opens ${path}, which is not a Studio page`)
	}
})

test('every Studio page is one the ticket route accepts', () => {
	for (const section of everySection()) {
		if (section.studio === null) continue
		assert.ok(section.studio.length <= 200, `${section.studio} is over 200 bytes`)
		assert.match(section.studio, /^\/project\/default(\/[a-z0-9_-]+)*$/)
	}
})

test('a page path names the project and the section', () => {
	const overview = sectionFor('') ?? { label: '', slug: '', kind: 'app' as const, studio: null }
	assert.equal(pagePath(ref, overview), `/projects/${ref}`)
	const site = sectionFor('site') ?? { label: '', slug: '', kind: 'app' as const, studio: null }
	assert.equal(pagePath(ref, site), `/projects/${ref}/site`)
})

test('a section that is not in the menu has none', () => {
	assert.equal(sectionFor('settings'), undefined)
	assert.equal(studioPath('settings'), null)
})
