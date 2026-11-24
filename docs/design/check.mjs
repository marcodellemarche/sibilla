#!/usr/bin/env node
// Checks the design system: the contrast of every pair the rules name, the hue
// distance from Supabase's brand green, the agreement of tokens.css' blocks, the
// palette table of system.md, and that preview.html holds no color of its own.
// No dependency: it reads the files and exits 1 with what failed.
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const designDir = dirname(fileURLToPath(import.meta.url))
const repoRoot = dirname(dirname(designDir))
const file = (name) => join(designDir, name)
const shown = (name) => relative(repoRoot, file(name))

const PALETTE = [
	'bg',
	'surface',
	'raised',
	'border',
	'control',
	'text',
	'muted',
	'primary',
	'on-primary',
	'link',
	'success',
	'info',
	'warning',
	'danger',
]
const RIDGE = ['ridge-green', 'ridge-blue']
const SURFACES = ['bg', 'surface', 'raised']
const TEXT_ON_SURFACES = ['text', 'muted', 'link', 'primary', 'success', 'info', 'warning', 'danger']
const TEXT_MIN = 4.5
const CONTROL_MIN = 3
const RIDGE_MIN = 3
const SUPABASE_GREEN_HUE = 153
const MIN_HUE_DISTANCE = 40

const failures = []
const fail = (message) => failures.push(message)

// --- colors ---------------------------------------------------------------

function parseHex(value) {
	const match = /^#([0-9a-f]{6})$/i.exec(value.trim())
	if (!match) return null
	const hex = match[1]
	return [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16))
}

function luminance([r, g, b]) {
	const channel = (c) => {
		const s = c / 255
		return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
	}
	return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
}

function contrast(a, b) {
	const [la, lb] = [luminance(a), luminance(b)]
	const [hi, lo] = la > lb ? [la, lb] : [lb, la]
	return (hi + 0.05) / (lo + 0.05)
}

function hue([r, g, b]) {
	const [rn, gn, bn] = [r / 255, g / 255, b / 255]
	const max = Math.max(rn, gn, bn)
	const min = Math.min(rn, gn, bn)
	const delta = max - min
	if (delta === 0) return 0
	let h
	if (max === rn) h = ((gn - bn) / delta) % 6
	else if (max === gn) h = (bn - rn) / delta + 2
	else h = (rn - gn) / delta + 4
	return (h * 60 + 360) % 360
}

function hueDistance(a, b) {
	const d = Math.abs(a - b) % 360
	return d > 180 ? 360 - d : d
}

// --- tokens.css -----------------------------------------------------------

const css = readFileSync(file('tokens.css'), 'utf8')

// The declarations of the block that starts at openIndex, one level deep.
function declarations(block) {
	const found = {}
	const re = /--sib-([a-z-]+)\s*:\s*([^;]+);/g
	let match
	while ((match = re.exec(block))) found[match[1]] = match[2].trim()
	return found
}

function blockAfter(selector, from = 0) {
	const start = css.indexOf(selector, from)
	if (start < 0) return null
	const open = css.indexOf('{', start)
	if (open < 0) return null
	let depth = 0
	for (let i = open; i < css.length; i++) {
		if (css[i] === '{') depth++
		else if (css[i] === '}') {
			depth--
			if (depth === 0) return css.slice(open + 1, i)
		}
	}
	return null
}

const themes = {}
for (const [name, selector] of [
	['dark', ':root'],
	['light-preference', '@media (prefers-color-scheme: light)'],
	['light', '[data-theme="light"]'],
	['dark-attribute', '[data-theme="dark"]'],
]) {
	const outer = blockAfter(selector)
	if (outer === null) {
		fail(`${shown('tokens.css')}: there is no ${selector} block`)
		continue
	}
	const inner = name === 'light-preference' ? blockAfter(':root', css.indexOf(selector)) : outer
	if (inner === null) {
		fail(`${shown('tokens.css')}: the ${selector} block has no :root inside it`)
		continue
	}
	themes[name] = declarations(inner)
}

// Every block carries the whole palette, and the two blocks of a theme agree.
for (const [block, values] of Object.entries(themes)) {
	for (const token of PALETTE) {
		if (!values[token]) fail(`${shown('tokens.css')}: the ${block} block has no ${token}`)
	}
}

function compareBlocks(a, b) {
	if (!themes[a] || !themes[b]) return
	for (const token of PALETTE) {
		const [x, y] = [themes[a][token], themes[b][token]]
		if (x && y && x.toLowerCase() !== y.toLowerCase()) {
			fail(`${shown('tokens.css')}: ${token} is ${x} in the ${a} block and ${y} in the ${b} one`)
		}
	}
}
compareBlocks('dark', 'dark-attribute')
compareBlocks('light', 'light-preference')

for (const token of RIDGE) {
	if (!themes.dark || !themes.dark[token]) {
		fail(`${shown('tokens.css')}: the :root block has no ${token}`)
		continue
	}
	for (const block of ['light', 'light-preference', 'dark-attribute']) {
		const value = themes[block] && themes[block][token]
		if (value && value.toLowerCase() !== themes.dark[token].toLowerCase()) {
			fail(`${shown('tokens.css')}: ${token} is ${value} in the ${block} block and ${themes.dark[token]} in :root`)
		}
	}
}

// --- the rules ------------------------------------------------------------

function checkTheme(theme) {
	const values = themes[theme]
	if (!values) return
	const rgb = (token) => {
		const value = values[token]
		if (!value) return null
		const parsed = parseHex(value)
		if (!parsed) {
			fail(`${shown('tokens.css')}: ${token} in ${theme} is not a #rrggbb color`)
			return null
		}
		return parsed
	}
	for (const token of PALETTE) rgb(token)

	const pair = (fg, bg, min) => {
		const [f, b] = [rgb(fg), rgb(bg)]
		if (!f || !b) return
		const ratio = contrast(f, b)
		if (ratio < min) {
			fail(
				`${shown('tokens.css')}: ${fg} ${values[fg]} on ${bg} ${values[bg]} in ${theme} is ${ratio.toFixed(2)}:1, the limit is ${min}:1`,
			)
		}
	}

	for (const fg of TEXT_ON_SURFACES) for (const bg of SURFACES) pair(fg, bg, TEXT_MIN)
	pair('on-primary', 'primary', TEXT_MIN)
	for (const bg of SURFACES) pair('control', bg, CONTROL_MIN)

	for (const token of ['primary', 'success']) {
		const color = rgb(token)
		if (!color) continue
		const distance = hueDistance(hue(color), SUPABASE_GREEN_HUE)
		if (distance < MIN_HUE_DISTANCE) {
			fail(
				`${shown('tokens.css')}: ${token} ${values[token]} in ${theme} is hue ${hue(color).toFixed(1)}, ${distance.toFixed(1)} degrees from Supabase's ${SUPABASE_GREEN_HUE}, the minimum is ${MIN_HUE_DISTANCE}`,
			)
		}
	}
}

checkTheme('dark')
checkTheme('light')

// The ridge tones are the same in both themes, so they are checked once, on the
// two backgrounds a terminal may have.
for (const ridge of RIDGE) {
	const value = themes.dark && themes.dark[ridge]
	const rgb = value && parseHex(value)
	if (!rgb) continue
	for (const [name, background] of [
		['black', [0, 0, 0]],
		['white', [255, 255, 255]],
	]) {
		const ratio = contrast(rgb, background)
		if (ratio < RIDGE_MIN) {
			fail(`${shown('tokens.css')}: ${ridge} ${value} on ${name} is ${ratio.toFixed(2)}:1, the limit is ${RIDGE_MIN}:1`)
		}
	}
}

// An <img> cannot read a custom property, so the mark holds its color itself.
for (const [color] of readFileSync(file('mark.svg'), 'utf8').matchAll(/#[0-9a-f]{3,8}\b/gi)) {
	if (color.toLowerCase() !== (themes.dark?.['ridge-blue'] ?? '').toLowerCase()) {
		fail(`${shown('mark.svg')}: the mark has ${color}, ridge-blue is ${themes.dark?.['ridge-blue']}`)
	}
}

// --- system.md ------------------------------------------------------------

const md = readFileSync(file('system.md'), 'utf8')
const tableRow = /^\|\s*`([a-z-]+)`\s*\|[^|]*\|\s*`(#[0-9a-fA-F]{6})`\s*\|\s*`(#[0-9a-fA-F]{6})`\s*\|/gm
const inTable = new Set()
let row
while ((row = tableRow.exec(md))) {
	const [, token, dark, light] = row
	inTable.add(token)
	for (const [theme, value] of [
		['dark', dark],
		['light', light],
	]) {
		const token_ = themes[theme] && themes[theme][token]
		if (!token_) {
			fail(`${shown('system.md')}: the palette table has ${token}, which tokens.css does not define`)
			continue
		}
		if (token_.toLowerCase() !== value.toLowerCase()) {
			fail(
				`${shown('system.md')}: the palette table says ${token} is ${value} in ${theme}, tokens.css says ${token_}`,
			)
		}
	}
}
for (const token of PALETTE) {
	if (!inTable.has(token)) fail(`${shown('system.md')}: the palette table has no ${token} row`)
}

// Every color the prose names, the two ridge tones included, is a token's.
const tokenColors = new Set()
for (const values of Object.values(themes)) {
	for (const value of Object.values(values)) tokenColors.add(value.toLowerCase())
}
const prose = /`(#[0-9a-fA-F]{6})`/g
let proseMatch
while ((proseMatch = prose.exec(md))) {
	if (!tokenColors.has(proseMatch[1].toLowerCase())) {
		fail(`${shown('system.md')}: it names the color ${proseMatch[1]}, which is no token in tokens.css`)
	}
}

// --- terminal-preview.sh --------------------------------------------------

// The banner's 24-bit codes are the two ridge tones, written a second time
// because a terminal needs the numbers.
const preview = readFileSync(file('terminal-preview.sh'), 'utf8')
const truecolor = [...preview.matchAll(/\\e\[38;2;(\d+);(\d+);(\d+)m/g)].map((m) =>
	[m[1], m[2], m[3]].map((n) => Number(n)),
)
for (const [token, expected] of [
	['ridge-green', themes.dark && themes.dark['ridge-green']],
	['ridge-blue', themes.dark && themes.dark['ridge-blue']],
]) {
	const rgb = expected && parseHex(expected)
	if (!rgb) continue
	if (!truecolor.some(([r, g, b]) => r === rgb[0] && g === rgb[1] && b === rgb[2])) {
		fail(`${shown('terminal-preview.sh')}: the banner never prints ${token} ${expected} as a 24-bit color`)
	}
}
for (const [r, g, b] of truecolor) {
	const hex = '#' + [r, g, b].map((n) => n.toString(16).padStart(2, '0')).join('')
	const ridge = RIDGE.map((token) => themes.dark && themes.dark[token])
	if (!ridge.includes(hex)) {
		fail(`${shown('terminal-preview.sh')}: the banner prints ${hex}, which is no ridge tone in tokens.css`)
	}
}

// --- the colors a file of the product may not hold ------------------------

// reportColors fails on every way a color can be written in a file that reads
// its colors from tokens.css, and on the line of each one.
function reportColors(where, text) {
	const stray = outsideAllowed(text)
	for (const [what, pattern] of [...COLOR_WRITINGS, ['a named color', namedColor]]) {
		for (const match of stray.matchAll(pattern)) {
			const line = stray.slice(0, match.index).split('\n').length
			fail(`${relative(repoRoot, where)}: line ${line} has ${what} ${match[0].trim()}, only tokens.css may hold one`)
		}
	}
}

// --- preview.html ---------------------------------------------------------

const html = readFileSync(file('preview.html'), 'utf8')

// The two terminal backgrounds and the 16 ANSI colors of the samples are the
// only colors preview.html may hold: a terminal's colors are the user's.
const ALLOWED = /\/\* allow-colors[\s\S]*?\/\* end-allow-colors \*\//g

// Blanked, not removed, so a reported line number is the file's own.
function outsideAllowed(text) {
	return text.replace(ALLOWED, (block) => block.replace(/[^\n]/g, ''))
}

// Every way a color can be written, not only as a hex literal: a named color,
// one of the newer color functions, a gradient in a data URL, an imported sheet.
const COLOR_WRITINGS = [
	['a hex color', /#[0-9a-fA-F]{3,8}\b/g],
	['an rgb() or rgba() color', /\brgba?\(/gi],
	['an hsl() or hsla() color', /\bhsla?\(/gi],
	['an oklch() color', /\boklch\(/gi],
	['a lab() or lch() color', /\b(?:lab|lch)\(/gi],
	['a color() color', /\bcolor\(/gi],
	['an imported sheet', /@import\b/gi],
	['an asset from outside', /url\(\s*["']?(?:https?:)?\/\//gi],
]
const NAMED = [
	'black',
	'silver',
	'gray',
	'grey',
	'white',
	'maroon',
	'red',
	'purple',
	'fuchsia',
	'green',
	'lime',
	'olive',
	'yellow',
	'navy',
	'blue',
	'teal',
	'aqua',
	'orange',
	'aliceblue',
	'beige',
	'coral',
	'crimson',
	'gold',
	'indigo',
	'ivory',
	'khaki',
	'lavender',
	'linen',
	'magenta',
	'orchid',
	'pink',
	'plum',
	'salmon',
	'sienna',
	'snow',
	'tan',
	'tomato',
	'turquoise',
	'violet',
	'wheat',
]
// A named color only where a value is expected: after a colon inside a rule.
const namedColor = new RegExp(
	`:\\s*(?:${NAMED.join('|')})\\s*(?:;|})`,
	'gi',
)
reportColors(file('preview.html'), html)
if (/<script/i.test(html)) fail(`${shown('preview.html')}: it has a <script>`)
if (/\b(?:src|href)\s*=\s*["']https?:/i.test(html)) {
	fail(`${shown('preview.html')}: it loads an asset from outside the repository`)
}

// --- the console ----------------------------------------------------------

// The console is the second place with a look of its own: its stylesheet reads
// the tokens and nothing else, and no template carries a color or a style.

const consoleDir = join(repoRoot, 'cmd', 'sibilla-console')
const templatesDir = join(consoleDir, 'templates')

const consoleCSS = join(consoleDir, 'static', 'console.css')
reportColors(consoleCSS, readFileSync(consoleCSS, 'utf8'))

// A template holds no style of its own: no <style> block, no style attribute,
// and no color either, since a color there is one tokens.css does not know.
for (const name of readdirSync(templatesDir)) {
	if (!name.endsWith('.html')) continue
	const where = join(templatesDir, name)
	const text = readFileSync(where, 'utf8')
	text.split('\n').forEach((line, index) => {
		if (/<style/i.test(line)) fail(`${relative(repoRoot, where)}: line ${index + 1} has a <style> block, the console's stylesheet is /static/console.css`)
		if (/\sstyle\s*=/i.test(line)) fail(`${relative(repoRoot, where)}: line ${index + 1} has a style attribute, the console's stylesheet is /static/console.css`)
	})
	reportColors(where, text)
}

// --- the console's application --------------------------------------------

// The application has no color of its own either, and no <style> and no style
// attribute: its stylesheet is one file, and it reads the tokens.
const webDir = join(consoleDir, 'web')
const webStyles = join(webDir, 'src', 'styles', 'app.css')
reportColors(webStyles, readFileSync(webStyles, 'utf8'))

function sourcesOf(dir) {
	const found = []
	for (const entry of readdirSync(dir, { withFileTypes: true })) {
		const where = join(dir, entry.name)
		if (entry.isDirectory()) found.push(...sourcesOf(where))
		else if (/^(?!.*\.test\.ts$).*\.(tsx?|html)$/.test(entry.name)) found.push(where)
	}
	return found
}

for (const where of sourcesOf(join(webDir, 'src'))) {
	const text = readFileSync(where, 'utf8')
	text.split('\n').forEach((line, index) => {
		if (/<style/i.test(line)) fail(`${relative(repoRoot, where)}: line ${index + 1} has a <style> block, the application's stylesheet is src/styles/app.css`)
		if (/\sstyle\s*=/i.test(line)) fail(`${relative(repoRoot, where)}: line ${index + 1} has a style attribute, the application's stylesheet is src/styles/app.css`)
	})
	reportColors(where, text)
}
reportColors(join(webDir, 'index.html'), readFileSync(join(webDir, 'index.html'), 'utf8'))

// Every status class a page can carry has a dot color: a class without a rule
// draws a dot nobody can see. The classes are the ones system.md lists, plus
// the deploy's own live state, and each one is a `.status-<kind> i` rule.
const statusKinds = new Set()
for (const sheet of [consoleCSS, webStyles]) {
	for (const match of readFileSync(sheet, 'utf8').matchAll(/\.status-([a-z-]+)\s+i\b/g)) {
		statusKinds.add(match[1])
	}
}
for (const match of readFileSync(join(designDir, 'system.md'), 'utf8').matchAll(/^\|\s*`([a-z- ]+)`\s*\|\s*`(success|info|warning|danger|muted)`\s*\|/gm)) {
	const kind = match[1].replaceAll(' ', '-')
	if (!statusKinds.has(kind)) {
		fail(`${relative(repoRoot, consoleCSS)}: there is no .status-${kind} i rule, and system.md has that status`)
	}
}

// --- result ---------------------------------------------------------------

if (failures.length > 0) {
	for (const message of failures) console.error(message)
	console.error(`\n${failures.length} problem(s) in the design system`)
	process.exit(1)
}
console.log(`the design system holds: ${PALETTE.length} colors in 2 themes, every rule and every file`)
