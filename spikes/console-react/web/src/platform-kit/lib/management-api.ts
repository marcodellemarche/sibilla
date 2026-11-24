import createClient from 'openapi-fetch'
import { csrfToken } from '@/lib/api'

import type { paths } from './management-api-schema'

// Changed from upstream: the proxy lives at /api, not /api/supabase-proxy, and
// every write carries our forgery token, which the server refuses without.
export const client = createClient<paths>({ baseUrl: '/api' })

client.use({
  onRequest({ request }) {
    const method = request.method.toUpperCase()
    if (method !== 'GET' && method !== 'HEAD') {
      request.headers.set('X-Sibilla-CSRF', csrfToken())
    }
    return request
  },
})
