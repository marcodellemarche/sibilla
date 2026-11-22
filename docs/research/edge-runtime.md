# Edge Runtime facts for serving deployed functions

Verified on 2026-11-21 on arm64 with the stock `public.ecr.aws/supabase/edge-runtime:v1.79.1` (the CLI 3.2.0 bundler tag, decision 0016) and the operator image `ghcr.io/supabase-community/supabase-operator:v0.8.4`. Commands are in the sections below; the test functions were a `hello` function importing a sibling `./answer.ts`, and a `shared-user` function importing `../_shared/who.ts`.

## The operator's main service

- The operator embeds its main service in the `manager` binary (read with `strings` on the extracted image) and mounts it into the Edge Runtime pod; it defaults the runtime image to `supabase/edge-runtime:v1.77.9`.
- For each request it takes the first path segment as the function name and calls `EdgeRuntime.userWorkers.create({ servicePath: "/home/deno/functions/<name>", ... })` with no `maybeEszip` and no `poolKey`. It answers 404 when that path is not a directory.
- JWT verification is one switch for the whole runtime (`VERIFY_JWT`), checking HS256 against the JWT secret and ES256 or RS256 against a JWKS. There is no per-function `verify_jwt`.
- Workers get the container's whole environment plus `SUPABASE_FUNCTION_SLUG`, and one import map for every function, `/home/deno/functions/deno.jsonc`.

## Eszip handling in the stock image

- `servicePath` pointing at an eszip file, or at a directory holding only an eszip, fails with `could not find an appropriate entrypoint`. Only `maybeEszip` serves an eszip directly (spike 1, part 5).
- `edge-runtime unbundle --eszip <file> --output <dir>` extracts a plain eszip (`ESZIP2.3` magic) and refuses the CLI's upload format (`EZBR` followed by brotli) with `invalid eszip v2`: the brotli layer has to be removed first.
- `unbundle` writes the modules relative to the entrypoint's directory: `hello` gave `<dir>/index.ts` and `<dir>/answer.ts`, and `shared-user` gave `<dir>/index.ts` and `<dir>/../_shared/who.ts`, outside the output directory. Unbundling into `/home/deno/functions/<slug>` would therefore reproduce the `supabase/functions` layout, with every function's `_shared` landing in one place, and a crafted eszip can write outside the directory it is unbundled into.
- The image has `sh` and the usual Debian tools, so it can run as an init container.

## Commands

```sh
docker run --rm -v $d:/w -w /w/src public.ecr.aws/supabase/edge-runtime:v1.79.1 \
  bundle --entrypoint supabase/functions/hello/index.ts --output /w/hello.eszip
docker run --rm -v $d:/w public.ecr.aws/supabase/edge-runtime:v1.79.1 \
  unbundle --eszip /w/hello.eszip --output /w/out
docker run -d -p 127.0.0.1:19999:9000 -v $d:/w -v $d/fn:/fn \
  public.ecr.aws/supabase/edge-runtime:v1.79.1 start --main-service /w/main
```

The `EZBR` file was the plain eszip with the four magic bytes and a brotli stream from `github.com/andybalholm/brotli` v1.2.0, the same layout the CLI uploads.
