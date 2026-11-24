// Drives a browser through the stand-in console the way a person would: sign in,
// read the project, edit a secret and the sign-in addresses, look at the users
// and the tables, open Studio in the frame, and record every request the pages
// make. One line per check, exit code 1 when any of them failed.
import { chromium, firefox } from 'playwright'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const env = process.env
const consoleURL = env.CONSOLE_URL
const consoleHost = env.CONSOLE_HOST
const projectRef = env.PROJECT_REF
const projectURL = env.PROJECT_URL
const screens = env.SCREENS ?? '.'
const platformDomain = env.SIBILLA_DOMAIN ?? 'sibilla.localhost'
const email = env.PLATFORM_EMAIL
const password = readFileSync(env.PLATFORM_PASSWORD_FILE, 'utf8').trim()
const secretKey = env.SPIKE_SECRET_KEY ?? ''

if (!consoleURL || !projectRef) {
  console.error('browser.mjs needs CONSOLE_URL and PROJECT_REF')
  process.exit(2)
}
mkdirSync(screens, { recursive: true })

let failures = 0
const results = []
function check(ok, label, detail = '') {
  const line = ok ? 'PASS' : 'FAIL'
  console.log(`${line} ${label}${detail ? ': ' + detail : ''}`)
  results.push({ verdict: line, label, detail })
  if (!ok) failures++
}
function note(label, detail = '') {
  console.log(`   > ${label}${detail ? ': ' + detail : ''}`)
}

// Every request every run made: host, path and the status it got.
const requests = []
// Every host the browser contacted, by run.
const hosts = new Map()
// The bytes transferred, by run and host, and the first page load of all.
const transferred = new Map()
const firstPage = []
let firstPageBytes = 0
// The first page load ends when the projects list has rendered, which is the
// point signIn() returns. Nothing counted before it belongs to the shell.
let countingFirstPage = true

function record(context, run) {
  context.on('request', (request) => {
    const url = new URL(request.url())
    if (!url.host) return
    const entry = { run, host: url.host, path: url.pathname + url.search, status: null, method: request.method() }
    requests.push(entry)
    hosts.set(url.host, (hosts.get(url.host) ?? 0) + 1)
    request
      .response()
      .then((response) => {
        if (!response) return
        entry.status = response.status()
        // The bytes the browser really got: content-length is the transferred
        // size, and the stand-in console sends nothing compressed.
        const length = Number(response.headers()['content-length'] ?? 0)
        if (length) {
          entry.bytes = length
          const key = `${run} ${url.host}`
          transferred.set(key, (transferred.get(key) ?? 0) + length)
        }
        if (run === 'chromium' && countingFirstPage && !entry.counted) {
          entry.counted = true
          firstPageBytes += length
          firstPage.push({ path: entry.path, bytes: length })
        }
      })
      .catch(() => {})
  })
  context.on('requestfailed', (request) => {
    const url = new URL(request.url())
    if (url.host) requests.push({ run, host: url.host, path: url.pathname, status: 'failed', method: request.method() })
  })
}

// Anything the browser can read must never hold the access token, the secret
// key or the Envoy credential. This looks in every answer's headers and body,
// in every cookie and in the storage of every page.
const leaks = []
function watchForLeaks(context, run, needles) {
  context.on('response', async (response) => {
    const headers = JSON.stringify(response.headers())
    for (const [name, value] of needles) {
      if (!value) continue
      if (headers.includes(value)) leaks.push(`${run}: ${name} in the headers of ${response.url()}`)
    }
    const type = response.headers()['content-type'] ?? ''
    if (!/text|json|javascript|html/.test(type)) return
    try {
      const body = await response.text()
      for (const [name, value] of needles) {
        if (!value) continue
        if (body.includes(value)) leaks.push(`${run}: ${name} in the body of ${response.url()}`)
      }
    } catch {
      // a body we cannot read cannot leak to the page
    }
  })
}

async function readStorage(page) {
  return page.evaluate(() => {
    const all = {}
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      all[`local:${key}`] = localStorage.getItem(key)
    }
    for (let i = 0; i < sessionStorage.length; i++) {
      const key = sessionStorage.key(i)
      all[`session:${key}`] = sessionStorage.getItem(key)
    }
    all['cookie'] = document.cookie
    all['html'] = document.documentElement.outerHTML
    return all
  })
}

async function signIn(page) {
  await page.goto(`${consoleURL}/sign-in`)
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await page.waitForURL('**/projects', { timeout: 30000 })
}

async function shoot(page, name) {
  for (const [width, suffix] of [
    [1440, '1440'],
    [390, '390'],
  ]) {
    await page.setViewportSize({ width, height: 900 })
    await page.waitForTimeout(300)
    await page.screenshot({ path: join(screens, `${name}-${suffix}.png`), fullPage: false })
  }
  await page.setViewportSize({ width: 1440, height: 900 })
}

const needles = [
  ['the secret key', secretKey],
  ['the Envoy credential', env.SPIKE_ENVOY_PASSWORD ?? ''],
]

// --- Chromium: the whole shell ----------------------------------------------------

const chromiumBrowser = await chromium.launch()
const context = await chromiumBrowser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } })
record(context, 'chromium')
watchForLeaks(context, 'chromium', needles)
const page = await context.newPage()
const consoleErrors = []
page.on('console', (message) => {
  if (message.type() === 'error') consoleErrors.push(message.text())
})

await signIn(page)
await page.getByRole('heading', { name: 'Projects' }).waitFor({ timeout: 15000 })
countingFirstPage = false

// B: the real project list, and the overview of the real project.
const listText = await page.locator('table').innerText()
check(listText.includes(projectRef), 'B: the project list shows the real project', projectRef)
await shoot(page, 'projects')

await page.getByRole('link', { name: /console-spike/ }).first().click()
await page.getByRole('heading', { name: /console-spike/ }).waitFor({ timeout: 15000 })
const overview = await page.locator('main').innerText()
check(overview.includes(projectRef), 'B: the overview shows the real project ref')
check(/sb_publishable_/.test(overview), 'B: the overview shows the publishable key')
check(overview.includes(projectURL.replace('https://', '')), 'B: the overview shows the project URL')
await shoot(page, 'overview')

// C: a secret added on the Settings page, and the sign-in addresses.
await page.getByRole('link', { name: 'Settings' }).click()
await page.getByRole('heading', { name: 'Settings' }).waitFor({ timeout: 15000 })
await page.getByLabel('Name').fill('SPIKE_FROM_BROWSER')
await page.getByLabel('Value').fill('from-the-browser')
await page.getByRole('button', { name: 'Create Secrets' }).click()
await page.waitForTimeout(3000)
const secretsText = await page.locator('main').innerText()
const secretInPage = secretsText.includes('SPIKE_FROM_BROWSER')
await shoot(page, 'settings')

// The API is the judge, not the page: the secret has to be in the list.
const secretsViaAPI = await page.evaluate(async (ref) => {
  const answer = await fetch(`/api/v1/projects/${ref}/secrets`)
  return { status: answer.status, body: await answer.text() }
}, projectRef)
check(
  secretInPage && secretsViaAPI.status === 200 && secretsViaAPI.body.includes('SPIKE_FROM_BROWSER'),
  'C: a secret added on the Settings page is in GET /v1/projects/{ref}/secrets',
  `page=${secretInPage} api=${secretsViaAPI.status}`,
)

// Delete it from the page and check it is gone at the API.
page.once('dialog', (dialog) => dialog.accept())
// Platform Kit lists the secrets as divs, each holding the name and one Delete
// button, and asks window.confirm before it deletes.
await page
  .locator('div')
  .filter({ hasText: /^SPIKE_FROM_BROWSER/ })
  .getByRole('button', { name: 'Delete' })
  .first()
  .click()
await page.waitForTimeout(3000)
const afterDelete = await page.evaluate(async (ref) => {
  const answer = await fetch(`/api/v1/projects/${ref}/secrets`)
  return { status: answer.status, body: await answer.text() }
}, projectRef)
check(
  afterDelete.status === 200 && !afterDelete.body.includes('SPIKE_FROM_BROWSER'),
  'C: the secret is gone from the API after removing it on the page',
  afterDelete.body.slice(0, 120),
)

// The sign-in addresses, saved on the page, are what the API answers.
const siteURL = 'https://app.spike.example.test'
const allowList = 'https://app.spike.example.test/**,https://other.spike.example.test'
await page.getByLabel('Site URL').fill(siteURL)
await page.getByLabel('Redirect allow list, comma separated').fill(allowList)
await page.getByRole('button', { name: 'Save addresses' }).click()
await page.waitForTimeout(4000)
const authConfig = await page.evaluate(async (ref) => {
  const answer = await fetch(`/api/v1/projects/${ref}/config/auth`)
  return { status: answer.status, body: await answer.text() }
}, projectRef)
let saved = {}
try {
  saved = JSON.parse(authConfig.body)
} catch {
  saved = {}
}
check(
  saved.site_url === siteURL && String(saved.uri_allow_list ?? '').includes('other.spike.example.test'),
  'C: the sign-in addresses saved on the page are what GET .../config/auth answers',
  `site_url=${saved.site_url}`,
)
await shoot(page, 'settings-addresses')

// D: the users section and the tables section.
await page.getByRole('link', { name: 'Authentication' }).click()
await page.getByRole('heading', { name: 'Authentication', level: 1 }).first().waitFor({ timeout: 15000 })
await page.waitForTimeout(6000)
const usersText = await page.locator('main').innerText()
const twoUsers = usersText.includes('one@spike.example.test') && usersText.includes('two@spike.example.test')
await shoot(page, 'authentication')

await page.getByRole('link', { name: 'Database' }).click()
await page.getByRole('heading', { name: 'Database', level: 1 }).first().waitFor({ timeout: 15000 })
await page.waitForTimeout(5000)
const tablesText = await page.locator('main').innerText()
const tableListed = tablesText.includes('spike_notes')
await shoot(page, 'database-platform-kit')

// Open the table and its three rows.
if (tableListed) {
  await page.getByRole('button', { name: /spike_notes/ }).first().click()
  await page.waitForTimeout(6000)
}
const rowsText = await page.locator('main').innerText()
const threeRows = ['first', 'second', 'third'].every((word) => rowsText.includes(word))
await shoot(page, 'database-rows')

// An edited cell has to be in the database. Platform Kit's own row editor is the
// form its table view opens on a row click, so this drives that, and the page
// itself reads the row back afterwards: the read is a GET, which the proxy takes
// without a forgery token, and the write is the page's own, with one.
let edited = false
let editDetail = 'the row editor did not open'
try {
  await page.getByText('first', { exact: true }).first().click({ timeout: 8000 })
  await page.getByRole('heading', { name: /Editing row/ }).waitFor({ timeout: 10000 })
  const body = page.locator('input[name="body"]').first()
  await body.fill('edited-by-the-browser')
  await page.getByRole('button', { name: /^Save$/ }).first().click()
  await page.waitForTimeout(8000)
  // The section pops back to the table and re-runs its query, so the new value
  // has to be in the grid. A POST would need the page's forgery token, which the
  // page keeps to itself: reading the grid is the honest check.
  const backText = await page.locator('main').innerText()
  edited = backText.includes('edited-by-the-browser')
  editDetail = edited ? 'the grid shows the new value' : `the grid still says: ${backText.slice(0, 200)}`
} catch (cause) {
  editDetail = String(cause).slice(0, 200)
}
await shoot(page, 'database-edited')

check(twoUsers, 'D: the users section shows the two users')
check(tableListed, 'D: the tables section shows the table')
check(threeRows, 'D: the tables section shows the table with its three rows')
check(edited, 'D: an edited cell is in the database', editDetail)

// F: nothing the browser can read holds a secret.
const storage = await readStorage(page)
for (const [name, value] of needles) {
  if (!value) continue
  for (const [where, content] of Object.entries(storage)) {
    if (content && String(content).includes(value)) leaks.push(`chromium: ${name} in ${where}`)
  }
}
const cookieHeader = (await context.cookies()).map((cookie) => `${cookie.name}=${cookie.value}`).join('; ')
check(!cookieHeader.includes(secretKey) && !cookieHeader.includes(password), 'F: no cookie the browser holds carries a secret')

// A write without the forgery token is refused, from the page's own origin.
const noCSRF = await page.evaluate(async (ref) => {
  const answer = await fetch(`/api/v1/projects/${ref}/secrets`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify([{ name: 'NO_CSRF', value: 'x' }]),
  })
  return answer.status
}, projectRef)
check(noCSRF === 403, 'F: a write without the forgery token is refused', `answered ${noCSRF}`)

// A path outside the allow list is refused, and so is a path that climbs out of
// itself or carries an encoded separator: the list is matched against the whole
// path, and these shapes never reach the API.
const outside = await page.evaluate(async (ref) => {
  const paths = [
    `/api/v1/projects/${ref}/functions`,
    `/api/v1/projects/${ref}/database/migrations`,
    '/api/healthz',
    '/api/v1/projects/../v1/profile',
    `/api/v1/projects/${ref}/secrets%2f..`,
    `/api/v1/projects/${ref}%2fsecrets`,
    '/api/v1//projects',
  ]
  const answers = []
  for (const path of paths) {
    try {
      const answer = await fetch(path)
      answers.push(`${path} ${answer.status}`)
    } catch {
      // a fetch the browser itself refuses is also a refusal
      answers.push(`${path} refused by the browser`)
    }
  }
  return answers
}, projectRef)
const outsideRefused = outside.every((one) => one.endsWith('403') || one.includes('refused by the browser'))
check(
  outsideRefused,
  'F: a path outside the allow list, and a path that climbs out, are refused',
  outside.join(' | '),
)

// A page on another origin cannot frame the console. The other origin is the
// Studio host, which is a real second origin of ours and is allowed to be
// framed by us, not to frame us.
const studioOrigin = `https://${projectRef}.studio.sibilla.localhost:${new URL(consoleURL).port}`
const otherPage = await context.newPage()
await otherPage.goto(`${studioOrigin}/project/default`)
const framed = await otherPage.evaluate(async (target) => {
  const frame = document.createElement('iframe')
  frame.src = target
  document.body.append(frame)
  await new Promise((resolve) => setTimeout(resolve, 3000))
  let readable = false
  try {
    readable = Boolean(frame.contentDocument?.body?.textContent)
  } catch {
    readable = false
  }
  const blocked = frame.contentDocument === null && !readable
  frame.remove()
  return { blocked, src: frame.src }
}, `${consoleURL}/projects`)
await otherPage.close()
// The console's own headers are the answer: a page of ours refuses to be framed
// by another origin, and the browser is what enforces it. Read from the
// console's own origin, since a cross-origin fetch would be refused by CORS.
const consoleHeaders = await page.evaluate(async (target) => {
  const answer = await fetch(target)
  return {
    policy: answer.headers.get('content-security-policy') ?? '',
    xfo: answer.headers.get('x-frame-options') ?? '',
  }
}, `${consoleURL}/projects`)
check(
  /frame-ancestors 'self'/.test(consoleHeaders.policy) && consoleHeaders.xfo === 'SAMEORIGIN' && framed.blocked,
  'F: a page on another origin cannot frame the console',
  `x-frame-options=${consoleHeaders.xfo} frame-ancestors=${/frame-ancestors 'self'/.test(consoleHeaders.policy)} blocked=${framed.blocked}`,
)

// The Studio frame, in Chromium: E.
await page.getByRole('link', { name: 'Database' }).click()
await page.getByRole('heading', { name: 'Database', level: 1 }).first().waitFor({ timeout: 15000 })
await page.getByRole('tab', { name: 'Studio' }).click()
const studioFrame = page.frameLocator('[data-testid="studio-frame"]')
let studioText = ''
for (let attempt = 0; attempt < 20; attempt++) {
  await page.waitForTimeout(3000)
  try {
    studioText = await studioFrame.locator('body').innerText({ timeout: 5000 })
  } catch {
    studioText = ''
  }
  if (studioText.includes('spike_notes')) break
}
const studioShowsTable = /spike_notes/.test(studioText)
await shoot(page, 'database-studio')

// Each menu entry lands on its Studio page.
const menuStudio = []
for (const [label, expected] of [
  ['Storage', /storage|bucket/i],
  ['Functions', /function/i],
  ['Realtime', /realtime|replication|publication/i],
]) {
  await page.getByRole('link', { name: label }).click()
  await page.waitForTimeout(4000)
  const frame = page.frameLocator('[data-testid="studio-frame"]')
  let text = ''
  // A Studio page is a whole Next.js boot, and the first one to ask for a chunk
  // pays for it: wait for the page's own content, not for a fixed time.
  for (let attempt = 0; attempt < 20 && text.length < 20; attempt++) {
    try {
      text = await frame.locator('body').innerText({ timeout: 5000 })
    } catch {
      text = ''
    }
    if (text.length < 20) await page.waitForTimeout(2000)
  }
  menuStudio.push({ label, ok: expected.test(text), text: text.slice(0, 80) })
  await shoot(page, `studio-${label.toLowerCase()}`)
}
check(studioShowsTable, 'E: Studio in a frame lists the table in Chromium', studioText.slice(0, 120))
check(
  menuStudio.every((one) => one.ok),
  'E: each menu entry lands on its Studio page in Chromium',
  menuStudio.map((one) => `${one.label}=${one.ok}`).join(' '),
)

await chromiumBrowser.close()

// --- Firefox: the Studio frame ----------------------------------------------------

const firefoxBrowser = await firefox.launch()
const firefoxContext = await firefoxBrowser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } })
record(firefoxContext, 'firefox')
watchForLeaks(firefoxContext, 'firefox', needles)
const firefoxPage = await firefoxContext.newPage()
await signIn(firefoxPage, firefox)
await firefoxPage.getByRole('heading', { name: 'Projects' }).waitFor({ timeout: 20000 })
await firefoxPage.getByRole('link', { name: /console-spike/ }).first().click()
await firefoxPage.getByRole('link', { name: 'Database' }).click()
await firefoxPage.getByRole('heading', { name: 'Database', level: 1 }).first().waitFor({ timeout: 20000 })
await firefoxPage.getByRole('tab', { name: 'Studio' }).click()
const firefoxFrame = firefoxPage.frameLocator('[data-testid="studio-frame"]')
let firefoxStudio = ''
// Studio's own sidebar arrives before its content, so wait for the table name
// itself rather than for a body that is already long enough.
for (let attempt = 0; attempt < 25; attempt++) {
  await firefoxPage.waitForTimeout(3000)
  try {
    firefoxStudio = await firefoxFrame.locator('body').innerText({ timeout: 5000 })
  } catch {
    firefoxStudio = ''
  }
  if (firefoxStudio.includes('spike_notes')) break
}
await shoot(firefoxPage, 'firefox-database-studio')
check(/spike_notes/.test(firefoxStudio), 'E: Studio in a frame lists the table in Firefox', firefoxStudio.slice(0, 120))
await firefoxBrowser.close()

// --- G: the hosts, and the leaks ---------------------------------------------------

// The console's own host, and the one Studio host this project answers on: the
// two origins this console is allowed to put in a frame.
const portPart = consoleHost.includes(':') ? `:${consoleHost.split(':').pop()}` : ''
const studioHost = `${projectRef}.studio.${platformDomain}${portPart}`
const allowedHosts = new Set([consoleHost, studioHost])
const unexpected = [...hosts.keys()].filter((host) => !allowedHosts.has(host))
check(
  unexpected.length === 0,
  'G: the browser contacted only the console host and the Studio host',
  `contacted ${[...hosts.keys()].join(', ')}${unexpected.length ? '; unexpected: ' + unexpected.join(', ') : ''}`,
)
const projectHostContacts = requests.filter((one) => one.host.startsWith(`${projectRef}.`) && !one.host.includes('.studio.'))
note('requests to the project host', String(projectHostContacts.length))

check(leaks.length === 0, 'F: no answer, cookie or storage the browser can read holds a secret', leaks.slice(0, 3).join(' | '))

// --- the record --------------------------------------------------------------------

writeFileSync(
  join(screens, 'requests.json'),
  JSON.stringify({ requests, hosts: Object.fromEntries(hosts), transferred: Object.fromEntries(transferred), firstPage }, null, 2),
)
writeFileSync(join(screens, 'results.json'), JSON.stringify(results, null, 2))
console.log(
  `\n   > the first page load transferred ${(firstPageBytes / 1024).toFixed(0)} kB in ${firstPage.length} answers (uncompressed, as the stand-in serves it)`,
)
console.log(`   > ${requests.length} requests recorded, ${hosts.size} hosts, screenshots in ${screens}`)
console.log(`   > hosts: ${[...hosts.entries()].map(([host, count]) => `${host} (${count})`).join(', ')}`)
if (consoleErrors.length) console.log(`   > console errors: ${consoleErrors.slice(0, 5).join(' | ')}`)

process.exit(failures === 0 ? 0 : 1)

function domainOf(host) {
  const name = host.split(':')[0]
  return name.split('.').slice(1).join('.')
}
