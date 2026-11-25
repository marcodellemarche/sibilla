// The backend sections of a project: the project's own Studio in a frame, with
// the section's name, its tabs and the two ways out of it.

import assert from 'node:assert/strict'
import test from 'node:test'
import { studioHandOff, studioViews, tabsOf, viewOf } from './studio.ts'

test('the seven pages are the five entries of the menu and the two tabs of Database', () => {
	assert.deepEqual(
		studioViews.map((view) => view.path),
		['database', 'database/sql', 'database/policies', 'authentication', 'storage', 'functions', 'realtime'],
	)
	assert.deepEqual(
		studioViews.map((view) => view.section),
		['database', 'sql', 'policies', 'users', 'storage', 'functions', 'realtime'],
	)
})

test('Database has its three tabs, in the menu’s order, and no other page has one', () => {
	const database = viewOf('database')
	assert.ok(database !== undefined)
	assert.deepEqual(
		tabsOf(database).map((view) => view.title),
		['Tables', 'SQL', 'Policies'],
	)
	assert.equal(tabsOf(database)[1], viewOf('sql'))
	for (const section of ['users', 'storage', 'functions', 'realtime']) {
		const view = viewOf(section)
		assert.ok(view !== undefined)
		assert.deepEqual(
			tabsOf(view).map((one) => one.title),
			[view.title],
			`${section} has a tab nobody asked for`,
		)
	}
})

test('a section name the server does not know is no view', () => {
	for (const section of ['', 'settings', 'DATABASE', '/project/default/editor']) {
		assert.equal(viewOf(section), undefined, `${section} was taken for a section`)
	}
})

test('the paths are under the project and never repeat the menu entry', () => {
	for (const view of studioViews) {
		assert.match(view.path, /^[a-z]+(\/[a-z]+)?$/, `${view.path} is not a path of one or two segments`)
	}
	assert.equal(new Set(studioViews.map((view) => view.path)).size, studioViews.length, 'two pages share an address')
})

test('the whole Studio is asked for by the server’s name, not by the console’s address', () => {
	const users = studioViews.find((view) => view.path === 'authentication')
	assert.ok(users !== undefined)
	assert.equal(studioHandOff('a'.repeat(20), users), `/projects/${'a'.repeat(20)}/studio?section=users`)
})
