// Loading the console at startup: the request clients reject with the
// response (see src/request/httpClient.ts) or a non-response value.

/**
 * whether a startup request failed because the backend could not reach
 * WeCom to re-check a WeCom account (HTTP 503): the console then offers a
 * retry instead of staying blank; the token is kept
 */
export const startupUnavailable = (err: unknown): boolean =>
  !!err &&
  typeof err === 'object' &&
  (err as { status?: unknown }).status === 503;
