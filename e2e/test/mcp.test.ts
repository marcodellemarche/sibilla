// The official MCP server against our API: unscoped with the account group,
// then scoped to the suite's project with database, development and functions.

import assert from 'node:assert/strict'
import test from 'node:test'
import { McpServer, refusedToken } from '../src/mcp.ts'
import { suiteContext } from '../src/env.ts'
import { cli, lastJsonLine } from '../src/cli.ts'
import { createHash } from 'node:crypto'
import { mkdtempSync, cpSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { e2eRoot } from '../src/env.ts'

const { projectName, projectRef, platformToken, cliProfile } = suiteContext()

type TableRow = { name?: string }
type TablesAnswer = { tables?: (TableRow & { [key: string]: unknown })[] }
type MigrationsAnswer = { migrations?: { version?: string; name?: string }[] }
type KeysAnswer = { keys?: { api_key?: string; name?: string; type?: string }[] }
type FunctionsAnswer = { functions?: { slug?: string; [key: string]: unknown }[] }
type FunctionAnswer = { slug?: string; files?: { name?: string; content?: string }[]; [key: string]: unknown }

// A migration name no other test writes, so list_migrations can be checked
// for exactly this one.
const migrationTable = 'mcp_notes'

// dbEnv strips the database password a developer's shell may carry, so the
// CLI mints a login role like everywhere else in the suite.
function dbEnv(): NodeJS.ProcessEnv {
	return Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('SUPABASE_DB_')))
}

test('the server lists the suite\'s project and its organization, unscoped', async (t) => {
	const server = await McpServer.start({ token: platformToken, features: ['account'] })
	t.after(() => server.close())

	const tools = new Set(await server.listTools())
	assert.ok(tools.has('list_projects'), `list_projects is not served: ${[...tools].join(', ')}`)
	assert.ok(tools.has('list_organizations'), 'list_organizations is not served')

	const projects = await server.callJson<{ projects: { ref: string; name: string; status: string }[] }>('list_projects')
	const mine = projects.projects.find((project) => project.ref === projectRef)
	assert.ok(mine !== undefined, `list_projects has no ${projectRef}: ${JSON.stringify(projects)}`)
	assert.equal(mine.name, projectName, 'the project came back with another name')
	assert.equal(mine.status, 'ACTIVE_HEALTHY', 'the project came back in another status')

	const got = await server.callJson<{ id: string; ref: string }>('get_project', { id: projectRef })
	assert.equal(got.ref, projectRef, 'get_project answered another ref')

	const organizations = await server.callJson<{ organizations: { id: string; slug: string; name: string }[] }>('list_organizations')
	assert.ok(organizations.organizations.length > 0, 'list_organizations answered none')
	const organization = await server.callJson<{ id: string; name: string }>(
		'get_organization',
		{ id: organizations.organizations[0]!.id },
	)
	assert.equal(organization.name, organizations.organizations[0]!.name, 'get_organization answered another name')

	// A token the platform refuses fails the tools: the server answers its own
	// fixed 401 message, so the model is told the token is the problem.
	const refused = await McpServer.start({ token: refusedToken(), features: ['account'] })
	t.after(() => refused.close())
	await assert.rejects(
		() => refused.call('list_projects'),
		/Unauthorized. Please provide a valid access token/,
		'a refused token did not fail the tools',
	)
})

test('the scoped server answers the database, development and functions tools', async (t) => {
	const server = await McpServer.start({
		token: platformToken,
		projectRef,
		features: ['database', 'development', 'functions'],
	})
	t.after(() => server.close())

	const tools = new Set(await server.listTools())
	for (const name of [
		'apply_migration', 'list_tables', 'list_migrations', 'execute_sql',
		'get_publishable_keys', 'generate_typescript_types',
		'list_edge_functions', 'get_edge_function',
	]) {
		assert.ok(tools.has(name), `${name} is not served: ${[...tools].join(', ')}`)
	}
	assert.ok(!tools.has('list_projects'), 'the account tools leaked into a scoped run')

	// apply_migration creates a table...
	await server.call('apply_migration', {
		name: migrationTable,
		query: `create table if not exists public.${migrationTable} (id int primary key, body text)`,
	})

	// ...the CLI sees it in its own history...
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-mcp-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdir, 'supabase'), { recursive: true })
	const options = { workdir, profile: cliProfile, token: platformToken, env: dbEnv() }
	const linked = cli(['link', '--project-ref', projectRef], options)
	assert.equal(linked.status, 0, `link exited ${linked.status}:\n${linked.output}`)
	const listed = cli(['migration', 'list', '--remote'], options)
	assert.equal(listed.status, 0, `migration list exited ${listed.status}:\n${listed.output}`)
	const history = lastJsonLine(listed.output) as { migrations?: { local?: string; remote?: string }[] }
	const versions = new Set((history.migrations ?? []).map((entry) => entry.remote))
	assert.ok(
		versions.size > 0 && [...versions].every((version) => version !== undefined),
		`migration list has no remote history:\n${listed.output}`,
	)

	// ...list_tables shows it, list_migrations shows the migration...
	const tables = await server.callJson<TablesAnswer>('list_tables')
	const table = (tables.tables ?? []).find((entry) => entry.name === `public.${migrationTable}`)
	assert.ok(table !== undefined, `list_tables has no public.${migrationTable}: ${JSON.stringify(tables)}`)

	const migrations = await server.callJson<MigrationsAnswer>('list_migrations')
	const applied = (migrations.migrations ?? []).find((entry) => entry.name === migrationTable)
	assert.ok(applied !== undefined, `list_migrations has no ${migrationTable}: ${JSON.stringify(migrations)}`)
	assert.ok(
		applied.version !== undefined && versions.has(applied.version),
		`the CLI's remote history has no ${applied.version}:\n${listed.output}`,
	)

	// ...execute_sql reads a row back...
	await server.call('execute_sql', { query: `insert into public.${migrationTable} (id, body) values (1, 'via mcp')` })
	const rows = await server.call('execute_sql', { query: `select body from public.${migrationTable} where id = 1` })
	assert.match(String(rows), /via mcp/, `execute_sql did not read the row back: ${String(rows)}`)

	// The SQL logs in as postgres: on a superuser login a reset role would
	// climb back to supabase_admin.
	const who = await server.call('execute_sql', { query: 'select session_user as login, current_user as runs_as' })
	assert.match(String(who), /login\W+postgres/, `execute_sql logs in as another role: ${String(who)}`)
	assert.match(String(who), /runs_as\W+postgres/, `execute_sql runs as another role: ${String(who)}`)

	// A uuid comes back as Postgres prints it, not as the driver's 16 bytes.
	const digest = createHash('md5').update('sibilla').digest('hex')
	const uuid = `${digest.slice(0, 8)}-${digest.slice(8, 12)}-${digest.slice(12, 16)}-${digest.slice(16, 20)}-${digest.slice(20)}`
	const typed = await server.call('execute_sql', { query: `select md5('sibilla')::uuid as some_id` })
	assert.ok(String(typed).includes(uuid), `execute_sql answered the uuid as ${String(typed)}, want ${uuid}`)

	// ...and a read-only server refuses the insert.
	const readOnly = await McpServer.start({
		token: platformToken,
		projectRef,
		readOnly: true,
		features: ['database', 'development', 'functions'],
	})
	t.after(() => readOnly.close())
	await assert.rejects(
		() => readOnly.call('execute_sql', { query: `insert into public.${migrationTable} (id, body) values (2, 'no')` }),
		/read-only|read only/i,
		'a read-only server accepted an insert',
	)
	const absent = await server.call('execute_sql', {
		query: `select count(*)::int as refused_rows from public.${migrationTable} where id = 2`,
	})
	assert.match(String(absent), /refused_rows\W+0\b/, `the refused insert left a row: ${String(absent)}`)

	// The publishable keys and the generated types answer.
	const keys = await server.callJson<KeysAnswer>('get_publishable_keys')
	assert.ok((keys.keys ?? []).length > 0, 'get_publishable_keys answered none')
	assert.ok(
		(keys.keys ?? []).every((key) => key.api_key !== undefined),
		'get_publishable_keys answered an empty key',
	)

	const types = await server.callJson<{ types: string }>('generate_typescript_types')
	assert.ok(
		(types.types ?? '').includes(migrationTable),
		'the generated types have no ' + migrationTable + ' table',
	)

	// The CLI deploys the suite's functions as sources (--use-api), so the body
	// route answers files: the platform holds no text sources of a bundle.
	const workdirFunctions = mkdtempSync(join(tmpdir(), 'sibilla-mcp-functions-'))
	cpSync(join(e2eRoot, 'supabase'), join(workdirFunctions, 'supabase'), { recursive: true })
	const functionsOptions = { workdir: workdirFunctions, profile: cliProfile, token: platformToken, env: dbEnv() }
	const functionsLinked = cli(['link', '--project-ref', projectRef], functionsOptions)
	assert.equal(functionsLinked.status, 0, `link exited ${functionsLinked.status}:\n${functionsLinked.output}`)
	const functionsDeployed = cli(['functions', 'deploy', '--use-api', '--yes'], functionsOptions)
	assert.equal(functionsDeployed.status, 0, `functions deploy --use-api exited ${functionsDeployed.status}:\n${functionsDeployed.output}`)

	const functions = await server.callJson<FunctionsAnswer>('list_edge_functions')
	const deployed = (functions.functions ?? []).map((entry) => entry.slug)
	assert.ok(
		deployed.includes('withshared') || deployed.includes('withsibling'),
		`list_edge_functions shows none of the suite's functions: ${JSON.stringify(functions)}`,
	)
	const slug = deployed.find((entry) => entry === 'withshared') ?? deployed[0]
	const withBody = await server.callJson<FunctionAnswer>('get_edge_function', { function_slug: slug })
	assert.ok((withBody.files ?? []).length > 0, `get_edge_function answered no files: ${JSON.stringify(withBody)}`)
	assert.ok(
		(withBody.files ?? []).some((file) => (file.content ?? '').includes('Deno.serve')),
		'get_edge_function answered no Deno.serve source',
	)
})
