// A function that imports a sibling module, so a deploy has to carry the import
// graph and not only the entrypoint.
import { answer } from "./answer.ts";

Deno.serve(() => new Response(answer()));
