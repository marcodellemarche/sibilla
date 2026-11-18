// Drives a browser through the spike console the way a user would: sign in, open
// each project's Studio from the project list, use it, and record every request
// the page makes. One line per check, exit code 1 if any failed.
//
//   node browser.mjs --user alice --projects 'a=studio-sibilla-a.sibilla.localhost,b=...'
//
// Expects Playwright to be installed next to this file (see verify.sh).
import { chromium } from 'playwright'
import { readFileSync } from 'node:fs'

const consoleURL = process.env.CONSOLE_URL ?? 'http://console.sibilla.localhost:18080'

function parseArgs(argv) {
  const args = { user: '', mode: 'host', projects: [], tables: {}, sees: [], secretFile: '' }
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i]
    const value = argv[++i]
    switch (flag) {
      case '--user':
        args.user = value
        break
      case '--mode':
        args.mode = value
        break
      case '--projects':
        args.projects = value.split(',').filter(Boolean)
        break
      case '--tables':
        args.tables = JSON.parse(value)
        break
      case '--sees':
        args.sees = value.split(',').filter(Boolean)
        break
      case '--secrets':
        args.secretFile = value
        break
      default:
        throw new Error(`unknown argument ${flag}`)
    }
  }
  if (!args.user || args.projects.length === 0) {
    throw new Error('usage: browser.mjs --user <name> --projects <ref=host,...>')
  }
  return args
}

const args = parseArgs(process.argv.slice(2))
const credentials = args.secretFile
  ? JSON.parse(readFileSync(args.secretFile, 'utf8'))
  : { passwords: [], login: {} }

let failures = 0
function check(ok, label, detail = '') {
  const line = ok ? 'PASS' : 'FAIL'
  console.log(`${line} [${args.user}/${args.mode}] ${label}${detail ? ': ' + detail : ''}`)
  if (!ok) failures++
}
function note(label, detail = '') {
  console.log(`   > [${args.user}/${args.mode}] ${label}${detail ? ': ' + detail : ''}`)
}

// Every request the browser makes, in order.
const requests = []

// A URL as the Studio sees it: host plus path, with the project path prefix of
// the path-prefix variant removed so both modes can be checked the same way.
function studioPath(url, prefix) {
  const u = new URL(url)
  let path = u.pathname
  if (prefix && path.startsWith(prefix)) path = path.slice(prefix.length) || '/'
  return path + u.search
}

const browser = await chromium.launch()
const context = await browser.newContext()

// Anything the console sends the browser must never carry the project's basic
// auth password, in a header or in a body.
const leaked = []
context.on('response', async (response) => {
  const url = response.url()
  const headers = response.headers()
  if (headers['www-authenticate']) {
    leaked.push(`${url} sent WWW-Authenticate: ${headers['www-authenticate']}`)
  }
  for (const password of credentials.passwords) {
    if (!password) continue
    if (headers['www-authenticate']?.includes(password)) {
      leaked.push(`${url} sent the basic auth password in WWW-Authenticate`)
    }
    const type = headers['content-type'] ?? ''
    if (!/text|json|javascript/.test(type)) continue
    try {
      const body = await response.text()
      if (body.includes(password)) leaked.push(`${url} (${response.status()}) has the password in its body`)
    } catch {
      // a body we cannot read (download, redirect) cannot leak anything to the page
    }
  }
})

const page = await context.newPage()
page.on('request', (request) => {
  const url = new URL(request.url())
  // data: and blob: URLs belong to the page itself and have no host.
  if (!url.host) return
  requests.push({ host: url.host, path: url.pathname + url.search, status: null })
  const last = requests[requests.length - 1]
  request.response().then((response) => {
    if (response) last.status = response.status()
  }).catch(() => {})
})
page.on('requestfailed', (request) => {
  note('request failed', `${request.url()} ${request.failure()?.errorText ?? ''}`)
})

// --- sign in ---------------------------------------------------------------------

const login = credentials.login[args.user]
await page.goto(`${consoleURL}/login`)
await page.fill('#user', args.user)
await page.fill('#pass', login ?? '')
await Promise.all([page.waitForURL(`${consoleURL}/`), page.click('#sign-in')])
const listed = await page.locator('li[id^="project-"]').evaluateAll((els) => els.map((el) => el.id.replace('project-', '')))
note('projects listed', listed.join(', ') || 'none')

// --- one Studio per project ------------------------------------------------------

const seenTables = {}

// The project list shows exactly the projects this account may open.
const shouldSee = args.sees.length ? args.sees : args.projects.map((entry) => entry.split('=')[0])
const missing = shouldSee.filter((ref) => !listed.includes(ref))
const extra = listed.filter((ref) => !shouldSee.includes(ref))
check(
  missing.length === 0 && extra.length === 0,
  `${args.user} sees ${shouldSee.join(', ') || 'nothing'} in the project list`,
  `listed ${listed.join(', ') || 'nothing'}${missing.length ? `, missing ${missing.join(', ')}` : ''}${extra.length ? `, should not see ${extra.join(', ')}` : ''}`,
)

for (const entry of args.projects) {
  const [ref, host] = entry.split('=')
  const prefix = args.mode === 'path' ? `/projects/${ref}/studio` : ''
  const url = args.mode === 'path' ? `${consoleURL}${prefix}/` : `http://${host}/`
  const table = args.tables[ref]

  if (!shouldSee.includes(ref)) {
    // Not this account's project: every path on its Studio host must be refused
    // by the console, and the browser must never get a page of it.
    const probes = ['/', '/project/default', '/api/platform/profile', '/api/platform/projects/default/database/tables', '/rest/v1/1']
    const answers = []
    for (const probe of probes) {
      const target = args.mode === 'path' ? `${consoleURL}${prefix}${probe}` : `http://${host}${probe}`
      const response = await page.request.get(target, { maxRedirects: 0 })
      answers.push(`${probe}=${response.status()}`)
    }
    const leakedPage = answers.filter((answer) => !answer.endsWith('=403'))
    check(leakedPage.length === 0, `${ref} refused to ${args.user} on every path`, answers.join(' '))
    continue
  }

  const startIndex = requests.length
  let navigation
  try {
    navigation = await page.goto(url, { waitUntil: 'domcontentloaded', timeout: 90_000 })
  } catch (err) {
    check(false, `${ref} opens`, `navigation failed: ${err.message.split('\n')[0]}`)
    continue
  }
  const title = await page.title().catch(() => '')
  const bodyText = await page.locator('body').innerText().catch(() => '')
  const studioLoaded =
    navigation.status() === 200 &&
    !/looking for something/i.test(bodyText) &&
    !/^Projects for /.test(bodyText.trim()) &&
    !/^\s*User\s*Password\s*Sign in/.test(bodyText.trim())
  const answer = await navigation.allHeaders().catch(() => ({}))
  const who = /^404 page not found/.test(bodyText.trim()) ? 'the console router' : 'Studio'
  const redirect = navigation.request().redirectedFrom()
  if (redirect) note(`${ref} redirect`, `${redirect.url()} -> ${navigation.url()} (location ${JSON.stringify(answer['location'] ?? '')})`)
  check(
    studioLoaded,
    `${ref} opens`,
    `HTTP ${navigation.status()} from ${who}, title ${JSON.stringify(title)}, content-type ${JSON.stringify(answer['content-type'] ?? '')}, body starts ${JSON.stringify(bodyText.replace(/\s+/g, ' ').slice(0, 120))}`,
  )
  if (!studioLoaded) {
    note(`${ref} skipped`, 'Studio did not load, so its editors are not checked')
    continue
  }

  // --- table editor: the project's own marker table must be listed --------------

  let tablesSeen = []
  try {
    const tablesURL = args.mode === 'path' ? `${consoleURL}${prefix}/project/default/database/tables` : `http://${host}/project/default/database/tables`
    await page.goto(tablesURL, { waitUntil: 'domcontentloaded', timeout: 90_000 })
    await page.waitForFunction(
      () => document.body.innerText.includes('Tables') && !/loading/i.test(document.body.innerText.slice(0, 400)),
      undefined,
      { timeout: 60_000 },
    )
    await page.waitForTimeout(2000)
    tablesSeen = await page.locator('a[href*="/database/tables/"]').evaluateAll((els) => els.map((el) => el.innerText.trim()))
    if (tablesSeen.length === 0) {
      // no table rows yet: the empty state names the tables it found in its filter
      tablesSeen = (await page.locator('body').innerText())
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => /^[a-z_][a-z0-9_]*$/.test(line))
    }
  } catch (err) {
    check(false, `${ref} table editor loads`, err.message.split('\n')[0])
  }
  const pageText = await page.locator('body').innerText().catch(() => '')
  seenTables[ref] = { table, pageText }

  if (!table) {
    note(`${ref} table editor`, `no marker table given, saw ${JSON.stringify(tablesSeen)}`)
  } else {
    const hasOwn = tablesSeen.includes(table) || pageText.includes(table)
    const others = Object.entries(args.tables).filter(([other, name]) => other !== ref && name && (tablesSeen.includes(name) || pageText.includes(name)))
    check(
      hasOwn && others.length === 0,
      `${ref} table editor lists ${table} and nothing of another project`,
      `listed ${JSON.stringify(tablesSeen)}${others.length ? ', also ' + JSON.stringify(others) : ''}`,
    )
  }

  // --- SQL editor: `select 1` returns 1 ------------------------------------------

  const sqlURL = args.mode === 'path' ? `${consoleURL}${prefix}/project/default/sql/new` : `http://${host}/project/default/sql/new`
  let sqlResult = ''
  let sqlOK = false
  try {
    await page.goto(sqlURL, { waitUntil: 'domcontentloaded', timeout: 90_000 })
    // The editor is monaco; wait for it to have mounted and taken the focus.
    const editor = page.locator('.monaco-editor textarea.inputarea').first()
    await editor.waitFor({ state: 'attached', timeout: 90_000 })
    await page.locator('.monaco-editor').first().click()
    await page.waitForTimeout(1000)
    await page.keyboard.press('ControlOrMeta+A')
    await page.keyboard.press('Delete')
    await page.keyboard.insertText('select 1 as spike_marker_value;')
    // Studio runs the query with Ctrl/Cmd+Enter, or the Run button.
    await page.keyboard.press('ControlOrMeta+Enter')
    const runButton = page.getByRole('button', { name: /^run/i }).first()
    if (await runButton.count()) await runButton.click().catch(() => {})
    // The results grid renders the column name the query asked for.
    await page
      .waitForFunction(() => /spike_marker_value/i.test(document.body.innerText), undefined, { timeout: 90_000 })
      .catch(() => {})
    await page.waitForTimeout(4000)
    sqlResult = (await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(-600)
    sqlOK = /spike_marker_value/.test(sqlResult) && /\b1\b/.test(sqlResult) && !/failed to run sql|error/i.test(sqlResult)
  } catch (err) {
    sqlResult = err.message.split('\n')[0]
  }
  check(sqlOK, `${ref} sql editor runs select 1`, sqlResult)

  // --- where did the page go ----------------------------------------------------

  const hosts = [...new Set(requests.slice(startIndex).map((r) => r.host))].sort()
  note(`${ref} hosts contacted`, hosts.join(', '))
}

// --- what the browser contacted --------------------------------------------------

const allHosts = [...new Set(requests.map((r) => r.host))].sort()
note('all hosts contacted', allHosts.join(', ') || 'none')
const allowedHosts = new Set([new URL(consoleURL).host, ...args.projects.map((entry) => entry.split('=')[1])])
const stray = allHosts.filter((host) => !allowedHosts.has(host))
check(stray.length === 0, 'browser stayed on the console and the Studio hosts', stray.length ? `also tried ${stray.join(', ')}` : allHosts.join(', '))
check(leaked.length === 0, 'no basic auth credential or WWW-Authenticate reached the browser', leaked.join('; '))

await browser.close()
process.exit(failures === 0 ? 0 : 1)
