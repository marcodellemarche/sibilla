// A function that imports from supabase/functions/_shared, so a deploy has to
// upload a file from outside its own directory.
import { greeting } from "../_shared/greeting.ts";

Deno.serve(() => new Response(greeting("withshared")));
