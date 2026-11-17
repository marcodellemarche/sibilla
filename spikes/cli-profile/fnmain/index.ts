// The project's main service: one request router for every function, based on
// docker/volumes/functions/main/index.ts in supabase/supabase at
// self-hosted/v0.8.4, trimmed to path routing and with the JWT checks out.
const ROOT = Deno.env.get("FUNCTIONS_ROOT") ?? "/service/functions";
const MODE = Deno.env.get("FUNCTIONS_MODE") ?? "dir";

const ERROR_HEADERS = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Headers": "authorization, x-client-info, apikey",
};

function errorResponse(status: number, code: string, message: string): Response {
  return Response.json({ code, message }, { status, headers: ERROR_HEADERS });
}

function workerOptions(name: string) {
  return {
    // Without an explicit pool key, an eszip worker has an empty service path
    // and every function would reuse the first worker created.
    poolKey: name,
    memoryLimitMb: 256,
    workerTimeoutMs: 400_000,
    envVars: [["SUPABASE_FUNCTION_SLUG", name]],
  };
}

async function workerFor(name: string) {
  if (MODE === "eszip") {
    let eszip: Uint8Array;
    try {
      eszip = await Deno.readFile(`${ROOT}/${name}.eszip`);
    } catch {
      return null;
    }
    return await EdgeRuntime.userWorkers.create({
      servicePath: "",
      maybeEszip: eszip,
      ...workerOptions(name),
    });
  }
  const servicePath = `${ROOT}/${name}`;
  try {
    const info = await Deno.stat(servicePath);
    if (!info.isDirectory) return null;
  } catch {
    return null;
  }
  return await EdgeRuntime.userWorkers.create({
    servicePath,
    ...workerOptions(name),
  });
}

Deno.serve(async (req: Request) => {
  const name = new URL(req.url).pathname.split("/")[1];
  if (!name) {
    return errorResponse(404, "NOT_FOUND", "Requested function was not found");
  }

  let worker;
  try {
    worker = await workerFor(name);
  } catch (e) {
    console.error(`${name}: could not create a worker`, e);
    return errorResponse(503, "BOOT_ERROR", "Function failed to start (please check logs)");
  }
  if (worker === null) {
    return errorResponse(404, "NOT_FOUND", "Requested function was not found");
  }

  try {
    const userReq = new Request(req);
    EdgeRuntime.applySupabaseTag(req, userReq);
    return await worker.fetch(userReq);
  } catch (e) {
    console.error(`${name}: worker request failed`, e);
    return errorResponse(500, "EDGE_FUNCTION_ERROR", "Internal Server Error");
  }
});
