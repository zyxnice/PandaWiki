/**
 * Page to open after logging in, from the login page's `redirect` parameter
 * (a path such as `/node/xxx?a=1`, written by the proxy and the chat when they
 * send a visitor to log in).
 *
 * The parameter comes from the URL, so anyone can put anything in it: it is
 * resolved as a URL against this site and used only when the result stays on
 * this site (same origin). Anything else — other sites, `//host`, `@host`,
 * `/\host`, `javascript:`, text that does not start with `/` — gives the home
 * page under the base path.
 *
 * @param redirect value of the `redirect` query parameter (already decoded once
 *   by URLSearchParams), or null when absent
 * @param basePath base path of the knowledge base (`''` or e.g. `/wiki`)
 * @param origin origin of the current page, e.g. `https://wiki.example.com`
 * @returns absolute URL on `origin`
 */
export function resolveLoginRedirect(
  redirect: string | null | undefined,
  basePath: string,
  origin: string,
): string {
  const sameSite = (url: string, fallback: string) => {
    try {
      const target = new URL(url, origin);
      return target.origin === origin ? target.href : fallback;
    } catch {
      return fallback;
    }
  };
  const home = sameSite(`${basePath}/`, new URL('/', origin).href);
  let path = redirect || '';
  try {
    // decoded once more, as before (callers pass encodeURIComponent(path))
    path = decodeURIComponent(path);
  } catch {
    return home;
  }
  if (!path.startsWith('/')) return home;
  return sameSite(`${basePath}${path}`, home);
}
