export interface RecordedCall {
  method: string;
  path: string;
  /** The query string; routes are matched without it. */
  query: URLSearchParams;
  /** The parsed JSON body of a write; undefined without one. */
  body?: unknown;
}

type Handler = (call: RecordedCall) => unknown;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

/**
 * A fake backend for `renderInHost({ addonFetch })`, routes keyed `METHOD /v1/path`. Unmocked
 * routes answer 404 in the backend's error envelope, so a page that calls more than a test
 * expects shows up as an error instead of hanging.
 */
export function createBackend(routes: Record<string, Handler>) {
  const calls: RecordedCall[] = [];
  const addonFetch = async (request: Request): Promise<Response> => {
    const url = new URL(request.url);
    const path = url.pathname.replace(/^\/addon-assets\/[^/]+\/api/, '');
    const text = await request.clone().text();
    const call: RecordedCall = { method: request.method, path, query: url.searchParams, body: text ? JSON.parse(text) : undefined };
    calls.push(call);
    const handler = routes[`${request.method} ${path}`] ?? matchPattern(routes, request.method, path);
    if (!handler) {
      return json({ error: { code: 'not_found', message: `no mock for ${request.method} ${path}` } }, 404);
    }
    const result = handler(call);

    return result instanceof Response ? result : json(result);
  };
  return { addonFetch, calls };
}

/** Routes may use `:id` segments, such as `POST /v1/setup/:step/verify`. */
function matchPattern(routes: Record<string, Handler>, method: string, path: string): Handler | undefined {
  for (const [pattern, handler] of Object.entries(routes)) {
    const [m, p] = pattern.split(' ');
    if (m !== method || !p?.includes(':')) continue;
    const re = new RegExp(`^${p.replace(/:[^/]+/g, '[^/]+')}$`);
    if (re.test(path)) return handler;
  }
  return undefined;
}

export const errorResponse = (status: number, code: string, message: string) =>
  json({ error: { code, message } }, status);
