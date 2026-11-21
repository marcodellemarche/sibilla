// Serves the secret the suite sets, so a `secrets set` has to reach the
// function's environment for the answer to change.
Deno.serve(() => new Response(Deno.env.get("SEEN_BY_FUNCTION") ?? "unset"));
