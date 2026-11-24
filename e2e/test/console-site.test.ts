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

// deployFolder writes a folder with the marker in its index.html, which is how a
// test tells which deploy the site is serving, and deploys it with the CLI.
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
// the ones it marks live.
function deploysOnPage(body: string): { numbers: number[]; live: number | null } {
	const numbers = [...body.matchAll(/<td class="number">(\d+)<\/td>/g)].map((match) => Number(match[1]))
	const live = /<span class="status status-live"><i><\/i>live<\/span> deploy (\d+)/.exec(body)
	return { numbers, live: live === null ? null : Number(live[1]) }
}

// rollback posts the Site page's form for a deploy, with the page's forgery
// token, and answers the page that follows the redirect.
async function rollback(browser: Browser, number: number): Promise<string> {
	const page = await browser.get(sitePath)
	const answer = await browser.post(`${sitePath}/rollback`, { csrf: browser.csrf(page.body), number: String(number) })
	assert.equal(answer.status, 303, `the rollback answered ${answer.status}:\n${answer.body}`)
	assert.equal(answer.location, sitePath, `the rollback redirected to ${String(answer.location)}`)
	const after = await browser.get(sitePath)
	assert.equal(after.status, 200, `the Site page answered ${after.status} after the rollback`)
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
	const projectUrl = target().projectUrl(projectRef)
	assert.ok(
		project.body.includes(projectUrl),
		`the project page does not show ${projectUrl}:\n${project.body}`,
	)

	// The Site page names the project, marks its own entry current and lists both
	// deploys with the person who made them.
	const page = await browser.get(sitePath)
	assert.equal(page.status, 200, `GET ${sitePath} answered ${page.status}:\n${page.body}`)
	assert.match(page.body, /aria-current="page"/, 'the Site entry is not marked current')
	assert.match(page.body, /<h1>/, 'the page has no header naming the project')
	const listed = deploysOnPage(page.body)
	assert.ok(listed.numbers.length >= 2, `the page lists ${JSON.stringify(listed.numbers)}, want at least two deploys`)
	const newest = Math.max(...listed.numbers)
	const earlier = newest - 1
	assert.ok(listed.numbers.includes(earlier), `the page does not list deploy ${earlier}`)
	assert.ok(listed.live !== null, `the page does not say which deploy is live:\n${page.body}`)
	const address = target().sitePublicOrigin(projectRef)
	assert.ok(
		page.body.includes(`href="${address}"`),
		`the page does not link the site's address ${address}:\n${page.body}`,
	)
	assert.match(page.body, new RegExp(credentials.email.replace(/[.+]/g, '\\$&')), 'the page does not name who deployed')

	// The newest deploy is the one the site serves, so the buttons start from a
	// known place whatever the files before left live.
	let after = await rollback(browser, newest)
	assert.equal(await servedMarker(), 'console-site two', 'the site does not serve the newest deploy')
	assert.match(after, new RegExp(`deploy ${newest} is live`), `the page does not say deploy ${newest} is live:\n${after}`)
	assert.doesNotMatch((await browser.get(sitePath)).body, new RegExp(`deploy ${newest} is live`), 'the notice survives a reload')

	// The earlier deploy comes live, and the site serves its bytes.
	after = await rollback(browser, earlier)
	assert.match(after, new RegExp(`deploy ${earlier} is live`), `the page does not say deploy ${earlier} is live:\n${after}`)
	assert.equal(await servedMarker(), 'console-site one', `the site does not serve deploy ${earlier}`)
	assert.equal(deploysOnPage(after).live, earlier, `the page does not mark deploy ${earlier} live:\n${after}`)

	// And the newer one comes back.
	after = await rollback(browser, newest)
	assert.equal(await servedMarker(), 'console-site two', `the site does not serve deploy ${newest} again`)
	assert.equal(deploysOnPage(after).live, newest, `the page does not mark deploy ${newest} live:\n${after}`)
	assert.match(after, new RegExp(`Roll back to deploy ${earlier}`), `the earlier deploy has no roll back button:\n${after}`)

	// A post without the forgery token is refused and moves nothing.
	const refused = await browser.post(`${sitePath}/rollback`, { number: String(earlier) })
	assert.equal(refused.status, 403, `a post without the forgery token answered ${refused.status}:\n${refused.body}`)
	assert.equal(await servedMarker(), 'console-site two', 'a refused post moved the live deploy')
	const still = deploysOnPage((await browser.get(sitePath)).body)
	assert.equal(still.live, newest, `a refused post moved the live deploy to ${still.live}`)

	// A stylesheet of the console answers with no session at all.
	const anonymous = new Browser()
	const stylesheet = await anonymous.get('/static/console.css')
	assert.equal(stylesheet.status, 200, `GET /static/console.css without a session answered ${stylesheet.status}`)
	assert.match(stylesheet.headers.get('content-type') ?? '', /^text\/css/, 'the stylesheet is not served as CSS')
	const tokens = await anonymous.get('/static/tokens.css')
	assert.equal(tokens.status, 200, `GET /static/tokens.css without a session answered ${tokens.status}`)
	assert.match(tokens.body, /--sib-bg/, 'the tokens file does not hold the palette')
})
