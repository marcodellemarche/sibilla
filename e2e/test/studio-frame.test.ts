// Studio in a frame of a page of the console's origin, in a real Chromium: the
// dark theme, none of Studio's chrome, our blue, the page asked for, the whole
// Studio in a tab, and the frame refused from another host of the domain.
//
// The few globals below are the ones the callbacks a page evaluates touch. The
// suite compiles without the DOM library, and adding it for one file would
// change the types of every other file's fetch.

import assert from 'node:assert/strict'
import test, { after, before } from 'node:test'
import { chromium, type Browser, type BrowserContext, type Frame, type Page } from 'playwright'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

declare const document: any
declare const window: any
declare function getComputedStyle(element: any): any

const { projectRef } = suiteContext()
const platformToken = target().platformToken()

// The pages the console frames, each with a word only that page's content
// holds: Studio's own menu names every section, so a word of the menu would
// pass on every page.
const pages: { path: string; word: string }[] = [
	{ path: '/project/default/editor', word: 'Search tables' },
	{ path: '/project/default/sql/new', word: 'Search queries' },
	{ path: '/project/default/database/policies', word: 'Automatically enable Row Level Security' },
	{ path: '/project/default/auth/users', word: 'Add user' },
	{ path: '/project/default/storage/files', word: 'New bucket' },
	{ path: '/project/default/functions', word: 'Run server-side logic' },
	{ path: '/project/default/realtime/inspector', word: 'Join a channel' },
]

// The table the editor has to list, made through Studio's own SQL route.
const table = 'sibilla_frame_notes'

let browser: Browser
let context: BrowserContext
let consolePage: Page

before(async () => {
	browser = await chromium.launch({ args: target().browserArgs })
	context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 900 } })
	consolePage = await context.newPage()
	// A page of the console's own origin, which is the one origin that may
	// frame Studio. The sign-in page needs no session.
	await consolePage.goto(`${target().consolePublicUrl}/sign-in`)
})

after(async () => {
	await browser?.close()
})

// studioURL asks the API for a ticket that lands on a page and answers the
// address the browser takes it to.
async function studioURL(path: string): Promise<string> {
	const answer = await fetch(`${target().apiUrl}/platform/projects/${projectRef}/studio-ticket`, {
		method: 'POST',
		headers: { Authorization: `Bearer ${platformToken}`, 'Content-Type': 'application/json' },
		body: JSON.stringify({ path }),
		signal: AbortSignal.timeout(30000),
	})
	assert.equal(answer.status, 200, `the ticket route answered ${answer.status}`)
	const body = (await answer.json()) as { url: string }
	assert.ok(body.url !== undefined, `the ticket answer holds no url`)
	return body.url
}

// frameStudio puts Studio in a frame of a page of the console's origin and
// answers the frame once it has reached the page asked for.
async function frameStudio(page: Page, path: string): Promise<Frame> {
	const url = await studioURL(path)
	// The page carries the console's policy, which refuses a style attribute: an
	// iframe sized by one stays at 300 by 150, where Studio shows its phone layout.
	await page.setContent(`<iframe id="studio" src="${url}" width="1240" height="860" frameborder="0"></iframe>`)
	const deadline = Date.now() + 120_000
	while (Date.now() < deadline) {
		const frame = page.frames().find((one) => one.url().includes('.studio.') && one.url().endsWith(path))
		if (frame !== undefined && (await frame.textContent('body')) !== null) {
			// Studio paints its own menu before its content, so a test waits for
			// the word of its own page.
			return frame
		}
		await page.waitForTimeout(500)
	}
	throw new Error(`the frame never reached ${path}: ${page.frames().map((one) => one.url()).join(', ')}`)
}

// waitForWord waits until a frame's text holds a word, and answers that text.
async function waitForWord(frame: Frame, word: string, timeout = 90_000): Promise<string> {
	const deadline = Date.now() + timeout
	let text = ''
	while (Date.now() < deadline) {
		text = await frame.evaluate(() => document.body?.innerText ?? '')
		if (text.includes(word)) return text
		await new Promise((resolve) => setTimeout(resolve, 500))
	}
	throw new Error(`the frame never showed ${JSON.stringify(word)}, it says:\n${text.slice(0, 600)}`)
}

// shown says whether the first element a selector matches takes room on a page.
// An element that is not there at all is not shown either.
async function shown(frame: Frame | Page, selector: string): Promise<boolean> {
	return await frame.evaluate((one) => {
		const element = document.querySelector(one)
		return element !== null && element.getClientRects().length > 0
	}, selector)
}

// primaryColor is the computed background of the first primary button a page
// shows, in hex.
async function primaryColor(frame: Frame): Promise<string> {
	const color = await frame.evaluate(() => {
		const button = [...document.querySelectorAll('.bg-primary-solid, [class*="bg-primary-solid"]')].find(
			(element) => element.getClientRects().length > 0,
		)
		if (button === undefined) return null
		const canvas = document.createElement('canvas').getContext('2d')
		if (canvas === null) return null
		canvas.fillStyle = '#000000'
		canvas.fillStyle = getComputedStyle(button).backgroundColor
		return canvas.fillStyle
	})
	assert.ok(color !== null, 'the page shows no primary button')
	return color
}

// stylesheets is the href of every stylesheet a document loads.
async function stylesheets(frame: Frame | Page): Promise<string[]> {
	return await frame.evaluate(() =>
		[...document.querySelectorAll('link[rel="stylesheet"]')].map((one) => one.getAttribute('href') ?? ''),
	)
}

test('the frame lists a table of the project and shows none of Studio’s own chrome', async () => {
	// The table is made with the session the frame already has, through Studio's
	// own SQL route, so the editor has one to list.
	const first = await frameStudio(consolePage, '/project/default/editor')
	await first.evaluate(async (name) => {
		await fetch('/api/platform/pg-meta/default/query', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				query: `create table if not exists public.${name} (id bigint generated always as identity primary key, note text)`,
				disable_statement_timeout: false,
			}),
		})
	}, table)

	const frame = await frameStudio(consolePage, '/project/default/editor')
	await waitForWord(frame, table)

	assert.equal(await frame.evaluate(() => window.localStorage.getItem('theme')), 'dark', 'the frame is not dark')
	assert.equal(await shown(frame, 'header.h-11'), false, 'Studio’s header is still shown')
	assert.equal(
		await shown(frame, 'div.group.peer:has(> div > [data-sidebar="sidebar"])'),
		false,
		'Studio’s icon menu is still shown',
	)
	assert.equal(await shown(frame, 'div.fixed.bottom-4.right-4'), false, 'Studio’s promotion card is still shown')

	// Whatever Studio calls its header and its menu, its content starts in the
	// frame's corner only when neither takes room.
	const corner = await frame.evaluate(() => {
		const box = document.querySelector('main')?.getBoundingClientRect()
		return box === undefined ? null : [Math.round(box.x), Math.round(box.y)]
	})
	assert.deepEqual(corner, [0, 0], `Studio's content starts at ${JSON.stringify(corner)}`)

	const loaded = await stylesheets(frame)
	assert.ok(
		loaded.some((href) => /^\/_sibilla\/frame\.[0-9a-f]{12}\.css$/.test(href)),
		`the frame loads no stylesheet of ours: ${JSON.stringify(loaded)}`,
	)
})

test('the menu inside a section stays, which is where a section’s pages are', async () => {
	const frame = await frameStudio(consolePage, '/project/default/database/policies')
	await waitForWord(frame, 'Schema Visualizer')
	assert.equal(await shown(frame, 'nav[role="menu"]'), true, 'the menu inside the section is hidden too')
})

test('the primary button takes our blue', async () => {
	const frame = await frameStudio(consolePage, '/project/default/sql/new')
	await waitForWord(frame, 'Search queries')
	assert.equal(await primaryColor(frame), '#7fb2e5', 'the primary button is not our blue')
})

test('every page the console frames lands on its own path and shows its own content', async () => {
	for (const one of pages) {
		const frame = await frameStudio(consolePage, one.path)
		await waitForWord(frame, one.word)
		assert.equal(new URL(frame.url()).pathname, one.path, `the frame of ${one.path} landed on ${frame.url()}`)
	}
})

test('the same address in a tab of its own is the whole Studio', async () => {
	const tab = await context.newPage()
	try {
		await tab.goto(await studioURL('/project/default/editor'))
		await tab.waitForURL(/\/project\/default\/editor$/, { timeout: 120_000 })
		const deadline = Date.now() + 120_000
		while (Date.now() < deadline && !(await shown(tab, 'header.h-11'))) {
			await tab.waitForTimeout(500)
		}
		assert.equal(await shown(tab, 'header.h-11'), true, 'a tab shows no Studio header')
		assert.equal(
			await shown(tab, 'div.group.peer:has(> div > [data-sidebar="sidebar"])'),
			true,
			'a tab shows no Studio icon menu',
		)
		const loaded = await stylesheets(tab)
		assert.equal(
			loaded.some((href) => href.includes('/_sibilla/')),
			false,
			`a tab loads the frame's stylesheet: ${JSON.stringify(loaded)}`,
		)
	} finally {
		await tab.close()
	}
})

test('another host of the domain cannot frame Studio', async () => {
	// The tenant host runs tenant code and is on the same site, so its frame
	// carries the Studio cookie: it is exactly the frame that has to be refused.
	const page = await context.newPage()
	try {
		await page.goto(`${target().projectPublicUrl(projectRef)}/auth/v1/health`)
		const url = await studioURL('/project/default/editor')
		let refused: (said: string) => void = () => {}
		const refusal = new Promise<string>((resolve) => {
			refused = resolve
			page.on('console', (message) => {
				if (message.text().includes('frame-ancestors')) resolve(message.text())
			})
		})
		const timer = setTimeout(() => refused(''), 60_000)
		try {
			await page.setContent(`<h1>tenant</h1><iframe id="studio" src="${url}" style="width:1000px;height:700px"></iframe>`)
			const said = await refusal
			assert.ok(said.includes('frame-ancestors'), `the browser said nothing about the frame: ${said}`)
			assert.ok(said.includes(target().consolePublicUrl), `the refusal does not name the console: ${said}`)
		} finally {
			clearTimeout(timer)
		}
		// A refused frame never reaches the page it asked for.
		const framed = page.frames().some((one) => one.url().includes('.studio.'))
		assert.equal(framed, false, 'the tenant host framed Studio')
	} finally {
		await page.close()
	}
})
