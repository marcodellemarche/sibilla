// The browser the Studio frame test drives: Playwright's Chromium, downloaded
// into .cache/ on first use, so a clone needs nothing but npm and network once.

import { spawnSync } from 'node:child_process'
import { existsSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import type { BrowserContext, Page } from 'playwright'
import { e2eRoot, repoRoot } from './env.ts'

// browsersPath is where Playwright keeps its browsers: the repository's own
// .cache, which is gitignored, rather than a home directory no CI run keeps.
export const browsersPath = join(repoRoot, '.cache', 'ms-playwright')

// ensureChromium downloads the pinned Chromium when the cache has none, and
// sets PLAYWRIGHT_BROWSERS_PATH so the launch finds it.
export function ensureChromium(): void {
	process.env.PLAYWRIGHT_BROWSERS_PATH = browsersPath
	if (downloaded()) return
	const install = spawnSync('node_modules/.bin/playwright', ['install', 'chromium'], {
		cwd: e2eRoot,
		encoding: 'utf8',
		env: process.env,
	})
	if (install.status !== 0) {
		throw new Error(`playwright install chromium exited ${install.status}:\n${install.stdout ?? ''}${install.stderr ?? ''}`)
	}
	if (!downloaded()) {
		throw new Error(`playwright install wrote no Chromium into ${browsersPath}`)
	}
}

// downloaded says whether the cache already holds a Chromium.
function downloaded(): boolean {
	if (!existsSync(browsersPath)) return false
	return readdirSync(browsersPath).some((name) => name.startsWith('chromium-'))
}

// countNetworkChanges counts the requests Chromium drops when an address of the host changes,
// as a Docker network made or removed does: a page that lost some may wait forever.
export function countNetworkChanges(context: BrowserContext): () => number {
	let lost = 0
	context.on('requestfailed', (request) => {
		if (request.failure()?.errorText === 'net::ERR_NETWORK_CHANGED') lost++
	})
	return () => lost
}

// visit opens a page, again when the host's network changed while it was loading.
export async function visit(page: Page, url: string): Promise<void> {
	for (let attempt = 1; ; attempt++) {
		try {
			await page.goto(url)
			return
		} catch (error) {
			if (attempt === 5 || !/net::ERR_NETWORK_CHANGED|chrome-error:/.test(String(error))) throw error
			console.log(`   > the host's network changed while ${new URL(url).pathname} was loading: opening it again`)
			await page.waitForTimeout(500)
		}
	}
}
