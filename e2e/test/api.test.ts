// The official CLI alone against the platform: list, link and a refused token,
// with the profile run.ts writes and the token in its environment. The same
// commands through sibilla are in sibilla.test.ts.

import assert from 'node:assert/strict'
import { mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { officialCli, readLinkFile } from '../src/cli.ts'
import { suiteContext } from '../src/env.ts'

type ProjectsListOutput = { name?: string; ref?: string }[]

const { projectName, projectRef, platformToken } = suiteContext()

test('the CLI lists the project created through the platform', () => {
	// projects list needs no config.toml; --workdir is the directory that
	// contains the supabase/ folder, so a plain empty temporary one does.
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-list-'))
	const result = officialCli(['projects', 'list', '--output-format', 'json'], {
		token: platformToken,
		workdir,
	})
	assert.equal(result.status, 0, `projects list exited ${result.status}:\n${result.output}`)
	const projects = JSON.parse((result.output.match(/\[[\s\S]*\]/) ?? [])[0] ?? 'null') as ProjectsListOutput | null
	assert.ok(projects !== null, `no JSON array in the output:\n${result.output}`)
	const found = projects.find((project) => project.ref === projectRef)
	assert.ok(found !== undefined, `the list has no project with ref ${projectRef}:\n${JSON.stringify(projects, null, 2)}`)
	assert.equal(found.name, projectName, `the ref is there but the name is ${found.name}`)
})

test('the CLI links the project', () => {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-link-'))
	const result = officialCli(['link', '--project-ref', projectRef], {
		token: platformToken,
		workdir,
	})
	assert.equal(result.status, 0, `link exited ${result.status}:\n${result.output}`)
	assert.equal(readLinkFile(workdir, 'project-ref'), projectRef, 'link wrote another ref into supabase/.temp/project-ref')
	assert.ok(readLinkFile(workdir, 'linked-project.json').includes(projectRef), 'linked-project.json does not mention the ref')
})

test('the CLI refuses a token the platform does not know', () => {
	const workdir = mkdtempSync(join(tmpdir(), 'sibilla-cli-refused-'))
	const result = officialCli(['projects', 'list', '--output-format', 'json'], {
		token: `sbp_${'c'.repeat(40)}`,
		workdir,
	})
	assert.notEqual(result.status, 0, `projects list with an unknown token exited 0:\n${result.output}`)
	assert.match(
		result.output,
		/ProjectsListUnexpectedStatusError[\s\S]*the access token is not valid/,
		`the failure is not the platform refusing the token:\n${result.output}`,
	)
})
