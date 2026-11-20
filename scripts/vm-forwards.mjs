// QEMU's user-mode networking takes an IPv4 host address only, so the ports
// scripts/vm.sh forwards are bound on 127.0.0.1 alone. A name under
// .localhost resolves to ::1 first on this host, so this listens on the same
// ports on ::1 and passes each connection to 127.0.0.1: nothing has to fall
// back from one address family to the other.

import { createServer, connect } from 'node:net'

const ports = process.argv.slice(2).map(Number)
if (ports.length === 0 || ports.some((port) => !Number.isInteger(port) || port <= 0 || port > 65535)) {
	console.error('usage: vm-forwards.mjs <port>...')
	process.exit(2)
}

const servers = ports.map((port) => {
	const server = createServer((incoming) => {
		const outgoing = connect({ host: '127.0.0.1', port })
		incoming.pipe(outgoing)
		outgoing.pipe(incoming)
		for (const socket of [incoming, outgoing]) {
			socket.on('error', () => {
				incoming.destroy()
				outgoing.destroy()
			})
		}
	})
	server.on('error', (error) => {
		console.error(`vm forwards: cannot listen on [::1]:${port}: ${error.message}`)
		process.exit(1)
	})
	server.listen({ host: '::1', port })
	return server
})

const stop = () => {
	for (const server of servers) server.close()
	process.exit(0)
}
process.on('SIGTERM', stop)
process.on('SIGINT', stop)
