// The official MCP server, spawned over stdio against the platform the suite
// runs on, driven through the official MCP client.

import { Client } from '@modelcontextprotocol/sdk/client/index.js'
import { getDefaultEnvironment, StdioClientTransport } from '@modelcontextprotocol/sdk/client/stdio.js'
import { existsSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { e2eRoot } from './env.ts'
import { target } from './target.ts'

const serverEntry = join(e2eRoot, 'node_modules', '@supabase', 'mcp-server-supabase', 'dist', 'cli.js')

// The environment the server and its Node child processes run in: the same
// one the CLI tests need, plus the platform's own CA when the target has one,
// the way a client that verifies TLS trusts it (NODE_EXTRA_CA_CERTS).
function mcpEnv(): Record<string, string> {
	// getDefaultEnvironment inherits only the sandbox-safe variables (PATH,
	// HOME, ...), the same list the SDK itself uses when none is given.
	const inherited = entriesOf(getDefaultEnvironment())
	const env: Record<string, string> = {
		...inherited,
		SUPABASE_TELEMETRY_DISABLED: '1',
		DO_NOT_TRACK: '1',
	}
	const ca = join(dirname(target().kubeconfigPath()), 'ca.crt')
	if (existsSync(ca)) env.NODE_EXTRA_CA_CERTS = ca
	return env
}

// isRecord narrows unknown to a JSON object.
function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value)
}

// contentText joins the text parts of one tool answer.
function contentText(content: unknown): string {
	if (!Array.isArray(content)) return ''
	return content
		.filter((part): part is { type: 'text'; text: string } =>
			typeof part === 'object' && part !== null && 'text' in part && (part as { type: string }).type === 'text',
		)
		.map((part) => part.text)
		.join('\n')
}

// entriesOf narrows the record the SDK returns to defined values only.
function entriesOf(env: Record<string, string>): Record<string, string> {
	return Object.fromEntries(Object.entries(env).filter(([, value]) => value !== undefined)) as Record<string, string>
}

// McpServer is one spawned server, its tools callable by name.
export class McpServer {
	readonly #client: Client
	readonly #transport: StdioClientTransport

	private constructor(client: Client, transport: StdioClientTransport) {
		this.#client = client
		this.#transport = transport
	}

	// start launches the pinned server in stdio mode against the platform.
	// projectRef scopes it to one project; features picks its tool groups.
	static async start(options: { token: string; projectRef?: string; readOnly?: boolean; features?: string[] }): Promise<McpServer> {
		const args = [serverEntry, '--api-url', target().apiUrl, '--access-token', options.token]
		if (options.projectRef !== undefined) args.push('--project-ref', options.projectRef)
		if (options.readOnly) args.push('--read-only')
		if (options.features !== undefined) args.push('--features', options.features.join(','))
		const transport = new StdioClientTransport({ command: process.execPath, args, env: mcpEnv() })
		const client = new Client({ name: 'sibilla-e2e', version: '1.0.0' })
		await client.connect(transport)
		return new McpServer(client, transport)
	}

	// listTools returns the names of every tool the server serves.
	async listTools(): Promise<string[]> {
		const listed = await this.#client.listTools()
		return listed.tools.map((tool) => tool.name)
	}

	// call runs one tool: the structured answer when the tool has an output
	// schema, its JSON text answer otherwise.
	async call(name: string, args: Record<string, unknown> = {}): Promise<unknown> {
		const result = await this.#client.callTool({ name, arguments: args })
		if (result.isError === true) {
			throw new Error(`the MCP tool ${name} failed: ${contentText(result.content)}`)
		}
		if (isRecord(result) && result.structuredContent !== undefined) return result.structuredContent
		const text = contentText(result.content)
		if (text === '') throw new Error(`the MCP tool ${name} answered nothing`)
		return text
	}

	// callJson runs one tool and parses its answer as JSON, text or structured.
	async callJson<T>(name: string, args: Record<string, unknown> = {}): Promise<T> {
		const answer = await this.call(name, args)
		if (isRecord(answer)) return answer as T
		return JSON.parse(String(answer)) as T
	}

	async close(): Promise<void> {
		await this.#client.close()
		await this.#transport.close()
	}
}

// A well-formed platform token the platform refuses: proving the tools pass a
// refusal through needs a token that looks right and is not one of ours.
const refusedToken = () => `sbp_${'r'.repeat(40)}`

export { refusedToken }
