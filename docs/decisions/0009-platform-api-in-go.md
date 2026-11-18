# 0009: The platform API is written in Go

Date: 2026-11-18. Status: accepted by the planner.

## Decision

The platform API, the 5432 router and any other server we write are Go, in one module at the repository root (`module sibilla`), one binary per directory under `cmd/`. The end-to-end suite is the exception: it drives supabase-js, so it is TypeScript on Node.

## Why

- Spike 1 wrote the stub API, the TLS router and the functions upload handling in Go with the standard library only. They worked, and the router needed byte-level protocol work that Go makes plain.
- The operator, k3s, Helm and `kubectl` are Go. Talking to the cluster through `client-go` needs no extra runtime.
- One static binary per component keeps the install to copying files and images we build ourselves.

## Consequences

- The console's server side is Go too. How it renders pages is decided when milestone 1 starts.
- `make check` runs the Go toolchain checks; the TypeScript checks cover only `e2e/`.
