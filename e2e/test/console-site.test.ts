// The console's Site page over HTTP with a cookie jar: two deploys, the list, the
// two buttons, the notice once, the forgery token, the stylesheet. It leaves the
// newest deploy live.

import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import test from 'node:test'
import { privateDirectory, sibilla, signedInFor } from '../src/cli.ts'
import { Browser, consoleCredentials, signIn } from '../src/console.ts'
import { suiteContext } from '../src/env.ts'
import { target } from '../src/target.ts'

const { projectRef } = suiteContext()
const credentials = consoleCredentials()
const sitePath = `/projects/${projectRef}/site`
const siteOrigin = target().siteOrigin(projectRef)

// deployFolder writes a folder whose index.html carries the marker, which is how
// a test tells which deploy the site serves, and deploys it with the CLI.
function deployFolder(marker: string): void {
	const folder = privateDirectory('sibilla-e2e-console-site-')
	writeFileSync(join(folder, 'index.html'), `<!doctype html><html><body><h1>${marker}</h1></body></html>`)
	const deployed = sibilla(['deploy', folder, '--project', projectRef], { signedIn: signedInFor(target().platformToken()) })
	assert.equal(deployed.status, 0, `sibilla deploy exited ${deployed.status}:\n${deployed.output}`)
}

// servedMarker is the marker the site serves at /, which is the deploy that is
// live right now.
async function servedMarker(): Promise<string> {
	const answer = await fetch(`${siteOrigin}/`, { redirect: 'manual', signal: AbortSignal.timeout(30000) })
	const body = await answer.text()
	const match = /<h1>([^<]*)<\/h1>/.exec(body)
	assert.ok(match !== null, `the site does not answer the deploy's page (${answer.status}):\n${body}`)
	return match[1] ?? ''
}

// deploysOnPage reads the deploy numbers the Site page lists, newest first, and
// the one it marks live.
function deploysOnPage(body: string): { numbers: number[]; live: number | null } {
	const numbers = [...body.matchAll(/<td class="number">(\d+)<\/td>/g)].map((match) => Number(match[1]))
	const live = /<span class="status status-live"><i><\/i>live<\/span> deploy (\d+)/.exec(body)
	return { numbers, live: live === null ? null : Number(live[1]) }
}

// rowOf is the table row of one deploy, from its number cell to the end of the
// row, so a test can look at that deploy's own cells and not the whole page.
function rowOf(body: string, number: number): string {
	const start = body.indexOf(`<td class="number">${number}</td>`)
	assert.ok(start >= 0, `the page has no row for deploy ${number}:\n${body}`)
	const rest = body.slice(start)
	const end = rest.indexOf('</tr>')
	return end < 0 ? rest : rest.slice(0, end)
}

// formOf reads the form of one row the way a person uses it: the action and the
// hidden fields the browser would send with the button.
function formOf(body: string, number: number): { action: string; fields: Record<string, string>; button: string } {
	const row = rowOf(body, number)
	const action = /<form method="post" action="([^"]+)">/.exec(row)?.[1]
	assert.ok(action !== undefined, `the row of deploy ${number} has no form:\n${row}`)
	const fields: Record<string, string> = {}
	for (const match of row.matchAll(/<input type="hidden" name="([^"]+)" value="([^"]*)">/g)) {
		fields[match[1] ?? ''] = match[2] ?? ''
	}
	const button = /<button[^>]*>([^<]*)<\/button>/.exec(row)?.[1]
	assert.ok(button !== undefined && button !== '', `the row of deploy ${number} has no button:\n${row}`)
	return { action, fields, button }
}

// submit presses the button of one row: its action and its own hidden fields,
// which is all a person has.
async function submit(browser: Browser, number: number): Promise<string> {
	const page = await browser.get(sitePath)
	const form = formOf(page.body, number)
	const answer = await browser.post(form.action, form.fields)
	assert.equal(answer.status, 303, `the form of deploy ${number} answered ${answer.status}:\n${answer.body}`)
	assert.equal(answer.location, sitePath, `the form of deploy ${number} redirected to ${String(answer.location)}`)
	const after = await browser.get(sitePath)
	assert.equal(after.status, 200, `the Site page answered ${after.status} after the form`)
	return after.body
}

test('the console lists the deploys, brings an earlier one live and back', async () => {
	// Two deploys of its own, so the numbers do not depend on the files before
	// this one.
	deployFolder('console-site one')
	deployFolder('console-site two')

	const browser = new Browser()
	await signIn(browser, credentials.email, credentials.password)

	// The project page links to the Site page and shows the project's own URL.
	const project = await browser.get(`/projects/${projectRef}`)
	assert.equal(project.status, 200, `GET /projects/${projectRef} answered ${project.status}`)
	assert.match(
		project.body,
		new RegExp(`href="/projects/${projectRef}/site"`),
		`the project page has no link to the Site page:\n${project.body}`,
	)
	const projectUrl = target().projectPublicUrl(projectRef)
	assert.ok(
		project.body.includes(projectUrl),
		`the project page does not show ${projectUrl}:\n${project.body}`,
	)

	// The Site page names the project, marks its own entry current and lists both
	// deploys, each row with the person who made it.
	const page = await browser.get(sitePath)
	assert.equal(page.status, 200, `GET ${sitePath} answered ${page.status}:\n${page.body}`)
	assert.match(page.body, new RegExp(`<title>Site of .+ · Sibilla</title>`), 'the tab does not name the page and the project')
	assert.match(page.body, /aria-current="page"/, 'the Site entry is not marked current')
	const listed = deploysOnPage(page.body)
	assert.ok(listed.numbers.length >= 2, `the page lists ${JSON.stringify(listed.numbers)}, want at least two deploys`)
	const newest = Math.max(...listed.numbers)
	const earlier = newest - 1
	assert.ok(listed.numbers.includes(earlier), `the page does not list deploy ${earlier}`)
	for (const number of [newest, earlier]) {
		const row = rowOf(page.body, number)
		assert.ok(row.includes(credentials.email), `the row of deploy ${number} does not name who deployed it:\n${row}`)
	}
	const address = target().sitePublicOrigin(projectRef)
	assert.ok(
		page.body.includes(`href="${address}"`),
		`the page does not link the site's address ${address}:\n${page.body}`,
	)

	// The CLI's last deploy is live already, and the page says so.
	assert.equal(listed.live, newest, `the page marks ${String(listed.live)} live, and the CLI last deployed ${newest}`)
	assert.equal(await servedMarker(), 'console-site two', 'the site does not serve the newest deploy')
	const earlierForm = formOf(page.body, earlier)
	assert.equal(earlierForm.button, `Roll back to deploy ${earlier}`, `the earlier row's button reads ${earlierForm.button}`)
	assert.ok(
		!/<form /.test(rowOf(page.body, newest)),
		`the live row has a form of its own:\n${rowOf(page.body, newest)}`,
	)

	// The earlier deploy comes live, and the site serves its bytes.
	let after = await submit(browser, earlier)
	assert.ok(
		after.includes(`deploy ${earlier} is live`),
		`the page does not say deploy ${earlier} is live:\n${after}`,
	)
	assert.equal(await servedMarker(), 'console-site one', `the site does not serve deploy ${earlier}`)
	assert.equal(deploysOnPage(after).live, earlier, `the page does not mark deploy ${earlier} live:\n${after}`)

	// The notice is shown once, and a reload does not repeat it.
	const reloaded = await browser.get(sitePath)
	assert.ok(
		!reloaded.body.includes(`deploy ${earlier} is live`),
		`the notice is still there after a reload:\n${reloaded.body}`,
	)

	// And the newer one comes back, by the button the page offers now.
	const newerForm = formOf(after, newest)
	assert.equal(newerForm.button, `Make deploy ${newest} live`, `the newer row's button reads ${newerForm.button}`)
	after = await submit(browser, newest)
	assert.ok(
		after.includes(`deploy ${newest} is live`),
		`the page does not say deploy ${newest} is live:\n${after}`,
	)
	assert.equal(await servedMarker(), 'console-site two', `the site does not serve deploy ${newest} again`)
	assert.equal(deploysOnPage(after).live, newest, `the page does not mark deploy ${newest} live:\n${after}`)
	assert.equal(formOf(after, earlier).button, `Roll back to deploy ${earlier}`, 'the earlier row lost its button')

	// A post without the forgery token is refused and moves nothing.
	const forged = formOf(after, earlier)
	const refused = await browser.post(forged.action, { ...forged.fields, csrf: '' })
	assert.equal(refused.status, 403, `a post without the forgery token answered ${refused.status}:\n${refused.body}`)
	assert.equal(await servedMarker(), 'console-site two', 'a refused post moved the live deploy')
	assert.equal(deploysOnPage((await browser.get(sitePath)).body).live, newest, 'a refused post moved the live deploy')

	// A stylesheet of the console answers with no session at all.
	const anonymous = new Browser()
	const stylesheet = await anonymous.get('/static/console.css')
	assert.equal(stylesheet.status, 200, `GET /static/console.css without a session answered ${stylesheet.status}`)
	assert.match(stylesheet.headers.get('content-type') ?? '', /^text\/css/, 'the stylesheet is not served as CSS')
	const tokens = await anonymous.get('/static/tokens.css')
	assert.equal(tokens.status, 200, `GET /static/tokens.css without a session answered ${tokens.status}`)
	assert.match(tokens.body, /--sib-bg/, 'the tokens file does not hold the palette')
})
