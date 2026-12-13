// What a test of a backend section needs: the frame of Studio on the console's
// page, the table it lists, the text it shows, and the sideways scroll.

import type { Frame, Page } from 'playwright'

declare const document: any
declare const location: any
declare const window: any
type Element = any

// How many requests the network had taken away when a frame last reached its page.
let settled = 0

/**
 * frameOf waits for a section's frame to reach its page and name it: the path
 * the frame starts with, and Studio's title. A frame whose requests the host's
 * network took away is opened again.
 */
export async function frameOf(one: Page, studio: string, title: string, networkChanges: () => number): Promise<Frame> {
	const deadline = Date.now() + 120_000
	let seen = { path: '', title: '', text: '' }
	let opened = Date.now()
	while (Date.now() < deadline) {
		if (networkChanges() > settled && Date.now() - opened > 8_000) {
			console.log(`   > the host's network changed and the page lost ${networkChanges() - settled} request(s): reloading the frame`)
			settled = networkChanges()
			opened = Date.now()
			await one.click('.project-header-actions button:has-text("Reload")')
		}
		// The handle is read again every round: a frame that follows the ticket's
		// redirect is a document of its own, and its address changes with it.
		const element = await one.$('iframe.studio-iframe')
		const frame = element === null ? null : await element.contentFrame()
		if (frame !== null) {
			const found = await frame
				.evaluate(() => ({ path: location.pathname, title: document.title, text: document.body?.innerText ?? '' }))
				.catch(() => ({ path: '', title: '', text: '' }))
			seen = found
			// Studio's title is the page's own name, the thing open inside it and the
			// project, and a page still starting says only the product: what is open
			// is remembered between frames, so the name is looked for anywhere in it.
			if (found.path.startsWith(studio) && (found.title.includes(title) || found.text.includes(title))) {
				settled = networkChanges()
				return frame
			}
		}
		await one.waitForTimeout(500)
	}
	const frames = await one.$$eval('iframe.studio-iframe', (all: Element[]) => all.map((each) => each.getAttribute('src') ?? ''))
	throw new Error(
		`the frame never reached ${studio} (${title}); the frames are ${JSON.stringify(frames)}, the frame says ${JSON.stringify({ path: seen.path, title: seen.title })}`,
	)
}

/** tableEntry is a table of the project in the frame's list: a link to the editor's own page of it. */
export function tableEntry(frame: Frame, name: string) {
	return frame.locator('a[href*="/project/default/editor/"]').filter({ hasText: new RegExp(`^${name}`) }).first()
}

/** shown says whether the first element a selector matches takes room on a page. */
export async function shown(frame: Frame, selector: string): Promise<boolean> {
	return await frame.evaluate((one: string) => {
		const element = document.querySelector(one)
		return element !== null && element.getClientRects().length > 0
	}, selector)
}

/** waitForText waits until a frame shows a text, and fails with what it shows. */
export async function waitForText(one: Page, frame: Frame, text: string, where: string): Promise<void> {
	const deadline = Date.now() + 90_000
	let seen = ''
	while (Date.now() < deadline) {
		seen = await frame.evaluate(() => document.body?.innerText ?? '').catch(() => '')
		if (seen.includes(text)) return
		await one.waitForTimeout(500)
	}
	throw new Error(`${where} never shows ${JSON.stringify(text)}:\n${seen.slice(0, 600)}`)
}

/** noSidewaysScroll fails on the sideways scroll a phone must not have. */
export async function noSidewaysScroll(one: Page, where: string): Promise<void> {
	const overflow = await one.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
	if (overflow > 0) throw new Error(`${where} scrolls sideways by ${overflow} px`)
}
