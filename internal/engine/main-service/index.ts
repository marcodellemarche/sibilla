// Sibilla's Edge Runtime main service: the request router for a project's
// deployed functions. It starts from the operator 0.8.4 main service
// (embedded in the manager binary of ghcr.io/supabase-community/
// supabase-operator:v0.8.4): routing, the JWT checks and the worker options are
// upstream's. What is ours is where a function's code comes from: not a
// directory the operator mounts, but the manifest the functions-sync sidecar
// switches atomically under FUNCTIONS_ROOT (current/manifest.json), which
// names the copy of each function's code and its secrets.

import * as jose from 'jsr:@panva/jose@6.2.15'

const FUNCTIONS_ROOT = Deno.env.get('SIBILLA_FUNCTIONS_ROOT') ?? '/var/lib/sibilla/functions'
const MANIFEST_PATH = `${FUNCTIONS_ROOT}/current/manifest.json`
const JWT_SECRET = Deno.env.get('JWT_SECRET')
const SUPABASE_JWKS = parseJwks(Deno.env.get('SUPABASE_JWKS'))
const LOCAL_JWKS = SUPABASE_JWKS ? jose.createLocalJWKSet(SUPABASE_JWKS) : null

const MAX_WORKER_RETRIES = 3
const memoryLimitMb = 256
// Keep the wall clock above the 150s request idle timeout configured on the
// runtime command line (upstream's comment, upstream's numbers).
const workerTimeoutMs = 400_000
const requestAbsentTimeoutMs = 60_000

// FunctionEntry is one function in the sidecar's manifest, and entrypoint is
// the file the runtime resolves the worker from, index.ts at the dir's root.
type FunctionEntry = {
  slug: string
  version: number
  verify_jwt: boolean
  // mode is "eszip" for a bundled deploy, "sources" for a --use-api one.
  mode: 'eszip' | 'sources'
  entrypoint?: string
  // dir is where the sidecar keeps this version: an eszip file for mode
  // "eszip", the uploaded source tree for mode "sources".
  dir: string
}

type Manifest = {
  revision: string
  functions: FunctionEntry[]
  secrets: Record<string, string>
  // secrets_revision is a digest of the secrets the sidecar computes, so no
  // value ever reaches the pool key.
  secrets_revision?: string
}

type AuthFailure = {
  code: RequestErrors
  message?: string
}

type FunctionFailure = {
  code: RequestErrors
  message: string
  status: number
}

export enum RequestErrors {
  InvalidLegacyJWT = 'UNAUTHORIZED_LEGACY_JWT',
  InvalidAsymmetricJWT = 'UNAUTHORIZED_ASYMMETRIC_JWT',
  InvalidTokenFormat = 'UNAUTHORIZED_INVALID_JWT_FORMAT',
  UnsupportedTokenAlgorithm = 'UNAUTHORIZED_UNSUPPORTED_TOKEN_ALGORITHM',
  MissingAuthHeader = 'UNAUTHORIZED_NO_AUTH_HEADER',
  NotFound = 'NOT_FOUND',
  BootError = 'BOOT_ERROR',
  EdgeFunctionError = 'EDGE_FUNCTION_ERROR',
  IdleTimeout = 'IDLE_TIMEOUT',
  WorkerResourceLimit = 'WORKER_RESOURCE_LIMIT',
  WorkerError = 'WORKER_ERROR',
  InvalidResponseStatusCode = 'INVALID_RESPONSE_STATUS_CODE',
}

const ERROR_CORS_HEADERS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Headers': 'authorization, x-client-info, apikey',
  'Access-Control-Expose-Headers': 'sb-error-code',
}

function parseJwks(raw: string | undefined): jose.JSONWebKeySet | null {
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw)
    if (parsed?.keys && Array.isArray(parsed.keys)) {
      return parsed as jose.JSONWebKeySet
    }
    return null
  } catch {
    return null
  }
}

// Errors from this router stay readable from browsers, as on the platform.
// Function responses keep the function's own CORS headers.
function getFunctionErrorResponse({ code, message, status }: FunctionFailure): Response {
  return Response.json(
    { code, message },
    {
      status,
      headers: { ...ERROR_CORS_HEADERS, 'sb-error-code': code },
    },
  )
}

function onError(e: unknown): Response {
  const ref = crypto.randomUUID()
  console.error(`unhandled error in request handler (ref: ${ref})`, e)
  return getFunctionErrorResponse({
    code: RequestErrors.BootError,
    message: `Internal Server Error (ref: ${ref})`,
    status: 503,
  })
}

function handleWorkerResponse(response: Response): Response {
  if (response.status < 500) return response
  const headers = new Headers(response.headers)
  headers.set('sb-error-code', RequestErrors.EdgeFunctionError)
  const exposedHeaders = (headers.get('Access-Control-Expose-Headers') ?? '')
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean)
  if (!exposedHeaders.some((name) => name.toLowerCase() === 'sb-error-code')) {
    exposedHeaders.push('sb-error-code')
  }
  headers.set('Access-Control-Expose-Headers', exposedHeaders.join(', '))
  return new Response(response.body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  })
}

function resolveRuntimeError(e: unknown): FunctionFailure {
  // These error classes are supplied by Edge Runtime, rather than stock Deno.
  if (e instanceof Deno.errors.InvalidWorkerCreation) {
    return {
      code: RequestErrors.BootError,
      message: 'Function failed to start (please check logs)',
      status: 503,
    }
  }
  if (e instanceof Deno.errors.WorkerRequestCancelled) {
    return {
      code: RequestErrors.WorkerResourceLimit,
      message: 'Function failed due to not having enough compute resources (please check logs)',
      status: 546,
    }
  }
  if (e instanceof Deno.errors.WorkerRequestIdleTimeout) {
    return {
      code: RequestErrors.IdleTimeout,
      message: 'Request idle timeout limit (150s) reached',
      status: 504,
    }
  }
  if (
    (e instanceof RangeError || e instanceof Deno.errors.InvalidWorkerResponse) &&
    e.message.includes('is not equal to 101 and outside the range [200, 599]')
  ) {
    return {
      code: RequestErrors.InvalidResponseStatusCode,
      message: 'Function returned an invalid HTTP status code (please check logs)',
      status: 500,
    }
  }
  if (
    e instanceof Deno.errors.WorkerAlreadyRetired ||
    e instanceof Deno.errors.InvalidWorkerResponse
  ) {
    return {
      code: RequestErrors.WorkerError,
      message: 'Function exited due to an error (please check logs)',
      status: 500,
    }
  }
  return { code: RequestErrors.EdgeFunctionError, message: 'Internal Server Error', status: 500 }
}

async function readManifest(): Promise<Manifest | null> {
  try {
    return JSON.parse(await Deno.readTextFile(MANIFEST_PATH)) as Manifest
  } catch {
    // No manifest yet: the sidecar has not finished its first sync.
    return null
  }
}

function extractBearerToken(authHeader: string | null): string | null {
  const tokenParts = (authHeader ?? '').trim().split(/\s+/)
  const [bearer, token] = tokenParts
  if (bearer.toLowerCase() !== 'bearer' || tokenParts.length !== 2 || !token) {
    return null
  }
  return token
}

function getAuthToken(req: Request): string | AuthFailure {
  const authHeader = req.headers.get('authorization')
  const sbApiKeyCompatibilityToken = req.headers.get('sb-api-key')
  if (!authHeader && !sbApiKeyCompatibilityToken) {
    return {
      code: RequestErrors.MissingAuthHeader,
      message: 'Missing authorization header',
    }
  }
  const bearerToken = extractBearerToken(authHeader)
  const token = !bearerToken || bearerToken.startsWith('sb_')
    ? sbApiKeyCompatibilityToken
    : bearerToken
  if (!token) {
    return {
      code: RequestErrors.InvalidTokenFormat,
      message: 'Invalid JWT format',
    }
  }
  return token
}

function getAuthErrorResponse({ code, message = 'Invalid JWT' }: AuthFailure) {
  return Response.json(
    { code, message, msg: message },
    {
      status: 401,
      headers: { ...ERROR_CORS_HEADERS, 'sb-error-code': code },
    },
  )
}

async function isValidLegacyJWT(jwt: string): Promise<AuthFailure | null> {
  if (!JWT_SECRET) {
    console.error('JWT_SECRET not available for HS256 token verification')
    return { code: RequestErrors.InvalidLegacyJWT }
  }
  const secretKey = new TextEncoder().encode(JWT_SECRET)
  try {
    await jose.jwtVerify(jwt, secretKey)
  } catch (e) {
    console.error('Symmetric Legacy JWT verification error', e)
    return { code: RequestErrors.InvalidLegacyJWT }
  }
  return null
}

async function isValidJWT(jwt: string): Promise<AuthFailure | null> {
  if (!LOCAL_JWKS) {
    console.error('JWKS not available for ES256/RS256 token verification')
    return { code: RequestErrors.InvalidAsymmetricJWT }
  }
  try {
    await jose.jwtVerify(jwt, LOCAL_JWKS)
  } catch (e) {
    console.error('Asymmetric JWT verification error', e)
    return { code: RequestErrors.InvalidAsymmetricJWT }
  }
  return null
}

async function isValidHybridJWT(jwt: string): Promise<AuthFailure | null> {
  let jwtAlgorithm: string | undefined
  try {
    jwtAlgorithm = jose.decodeProtectedHeader(jwt).alg
  } catch (e) {
    console.error('JWT format error', e)
    return { code: RequestErrors.InvalidTokenFormat, message: 'Invalid JWT format' }
  }
  if (typeof jwtAlgorithm !== 'string' || !jwtAlgorithm) {
    return { code: RequestErrors.InvalidTokenFormat, message: 'Invalid JWT format' }
  }
  if (jwtAlgorithm === 'HS256') {
    return await isValidLegacyJWT(jwt)
  }
  if (jwtAlgorithm === 'ES256' || jwtAlgorithm === 'RS256') {
    return await isValidJWT(jwt)
  }
  return {
    code: RequestErrors.UnsupportedTokenAlgorithm,
    message: `Unsupported JWT algorithm ${jwtAlgorithm}`,
  }
}

// verifyJWT checks the bearer token exactly the way upstream's single switch
// does, but per function, because verify_jwt is a per-function setting in the
// platform.
async function verifyJWT(req: Request): Promise<Response | null> {
  const token = getAuthToken(req)
  if (typeof token !== 'string') {
    return getAuthErrorResponse(token)
  }
  const authFailure = await isValidHybridJWT(token)
  if (authFailure) {
    return getAuthErrorResponse(authFailure)
  }
  return null
}

Deno.serve({ onError }, async (req: Request) => {
  const manifest = await readManifest()
  // The secrets revision rides in the pool key, so a `secrets set` with no
  // deploy still reaches the next request: the old worker drains and the new
  // one starts with the fresh environment.
  const secretsRevision = manifest?.secrets_revision ?? ''
  const url = new URL(req.url)
  const slug = url.pathname.split('/')[1]
  const fn = manifest?.functions.find((entry) => entry.slug === slug)
  if (fn === undefined) {
    // An unknown function, a removed one, or no manifest yet: all the same to
    // a caller.
    return getFunctionErrorResponse({
      code: RequestErrors.NotFound,
      message: 'Requested function was not found',
      status: 404,
    })
  }

  if (req.method !== 'OPTIONS' && fn.verify_jwt) {
    const refused = await verifyJWT(req)
    if (refused !== null) return refused
  }

  const poolKey = `${fn.slug}-${fn.version}-${secretsRevision}`
  let worker: Deno.UserWorker
  try {
    worker = await acquireWorker(fn, manifest?.secrets ?? {}, secretsRevision)
  } catch (e) {
    console.error(e)
    return getFunctionErrorResponse(resolveRuntimeError(e))
  }

  const callWorker = async (request: Request, retriesLeft = MAX_WORKER_RETRIES): Promise<Response> => {
    // Preserve the body before fetch() can consume it, even on a failed
    // attempt. Must run before `new Request(request)` below, which takes over
    // the body. The unread retry branch can buffer the entire body in
    // main-worker memory, even when the first attempt succeeds.
    const retryReq = retriesLeft > 0 ? request.clone() : null
    try {
      // Gateway-minted internal JWT is for this router only; never expose it
      // to user functions.
      const userReq = new Request(request)
      userReq.headers.delete('sb-api-key')
      EdgeRuntime.applySupabaseTag(request, userReq)
      return handleWorkerResponse(await worker.fetch(userReq))
    } catch (e) {
      // Retirement rejects before dispatch, so user code has not run yet.
      if (e instanceof Deno.errors.WorkerAlreadyRetired && retryReq) {
        console.warn(`${slug}: worker retired before dispatch; retrying (${retriesLeft} left)`)
        EdgeRuntime.applySupabaseTag(req, retryReq)
        return await callWorker(retryReq, retriesLeft - 1)
      }
      console.error(e)
      // A worker that died stays dead: keep it in the pool and every request
      // fails the same way. Drop it, so the next request retries a fresh one.
      if (
        e instanceof Deno.errors.WorkerAlreadyRetired ||
        e instanceof Deno.errors.InvalidWorkerResponse ||
        e instanceof Deno.errors.WorkerRequestCancelled
      ) {
        workers.delete(poolKey)
      }
      return getFunctionErrorResponse(resolveRuntimeError(e))
    }
  }
  return await callWorker(req)
})

// workers holds one user worker per function version and secrets revision. The
// pool key is slug, version and the secrets revision, so the first request after
// a deploy or a `secrets set` runs the new code or the fresh environment; the
// entries of the same slug with another key are dropped once a new worker
// exists, and the old workers drain on their own.
const workers = new Map<string, Deno.UserWorker>()

async function acquireWorker(
  fn: FunctionEntry,
  secrets: Record<string, string>,
  secretsRevision: string,
): Promise<Deno.UserWorker> {
  const poolKey = `${fn.slug}-${fn.version}-${secretsRevision}`
  const existing = workers.get(poolKey)
  if (existing !== undefined) return existing

  // The secrets of the manifest were read with the function out of it: what a
  // worker gets is the whole project's, like on the hosted platform.
  const envVarsObj = {
    ...Deno.env.toObject(),
    ...secrets,
    SUPABASE_FUNCTION_SLUG: fn.slug,
  }
  const envVars = Object.keys(envVarsObj).map((k) => [k, envVarsObj[k] as string])

  let worker: Deno.UserWorker
  const dir = `${FUNCTIONS_ROOT}/${fn.dir}`
  if (fn.mode === 'eszip') {
    const eszip = await Deno.readFile(`${dir}/body.eszip`)
    worker = await EdgeRuntime.userWorkers.create({
      servicePath: '',
      maybeEszip: eszip,
      poolKey,
      memoryLimitMb,
      workerTimeoutMs,
      context: { supervisor: { requestAbsentTimeoutMs } },
      envVars,
    })
  } else {
    worker = await EdgeRuntime.userWorkers.create({
      servicePath: dir,
      poolKey,
      memoryLimitMb,
      workerTimeoutMs,
      context: { supervisor: { requestAbsentTimeoutMs } },
      envVars,
    })
  }
  workers.set(poolKey, worker)
  // The pool only needs the current key of a slug: the workers of the old
  // versions keep draining while their requests run, but their entries have
  // nothing left to answer afterwards.
  for (const key of workers.keys()) {
    if (key !== poolKey && key.startsWith(`${fn.slug}-`)) workers.delete(key)
  }
  return worker
}
