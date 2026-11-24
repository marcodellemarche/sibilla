// The browser the Studio frame test drives: Playwright's Chromium, downloaded
// into .cache/ on first use, so a clone needs nothing but npm and network once.

import { spawnSync } from 'node:child_process'
import { existsSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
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
