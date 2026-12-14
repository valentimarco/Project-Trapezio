import type { HttpHandler } from 'msw'

/**
 * Dispatches a Request to the first matching handler, like msw's network
 * layer. The pinned runner is `oven/bun:1 bun run test`, and msw/node's
 * network patching does not take under bun (its `fetch` and `node:http`
 * are native; a probe with a catch-all handler still reached the real
 * network). `handler.run` is the same entry msw's interceptors call —
 * matching, params and resolver execution included — so tests exercise
 * the real handlers end to end; only the bun-incompatible patch layer
 * is skipped, and in the browser that layer is the service worker
 * anyway.
 */
export async function mswFetch(handlers: HttpHandler[], input: string, init?: RequestInit): Promise<Response> {
  const request = new Request(input, init)
  for (const handler of handlers) {
    const result = await handler.run({ request, requestId: 'mswFetch' })
    if (result) return result.response
  }
  throw new Error(`[mswFetch] no mock handler matched ${request.method} ${request.url}`)
}
