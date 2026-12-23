// The attachment cookie of the console. <img> requests cannot carry the
// bearer token, so the backend issues a short-lived HttpOnly cookie that the
// browser sends only to /static-file/. Kept free of React and UI imports so
// it can be unit tested in Node (tests/file-access.test.mjs).
//
// These requests run in the background and use fetch, not the request
// client: a failure only means that restricted pictures do not load, so there
// is no toast and no redirect (an expired login is noticed by the page's own
// requests).

/** The cookie lives 10 minutes; an open console renews it well before. */
export const FILE_SESSION_RENEW_MS = 4 * 60 * 1000;

/** Max wait for the cookie before the first page is shown anyway. */
export const FILE_SESSION_TIMEOUT_MS = 3000;

const request = (method: 'POST' | 'DELETE', token: string): Promise<unknown> =>
  fetch(`${window.__BASENAME__ || ''}/api/v1/file/session`, {
    method,
    headers: { Authorization: `Bearer ${token}` },
    // logging out navigates away right after
    keepalive: true,
  }).catch(() => undefined);

/** Issues or renews the cookie; never rejects and never waits too long. */
export const openFileSession = (token: string): Promise<void> => {
  let timer: ReturnType<typeof setTimeout> | undefined;
  return Promise.race([
    request('POST', token),
    new Promise(resolve => {
      timer = setTimeout(resolve, FILE_SESSION_TIMEOUT_MS);
    }),
  ]).then(() => clearTimeout(timer));
};

/** Ends the cookie at logout; call it while the token is still stored. */
export const closeFileSession = () => {
  const token = localStorage.getItem('panda_wiki_token');
  if (token) void request('DELETE', token);
};
