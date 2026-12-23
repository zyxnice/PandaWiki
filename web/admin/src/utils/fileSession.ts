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

const storedToken = () => localStorage.getItem('panda_wiki_token');

/**
 * Issues the cookie of the login token and renews it until stopped. ready
 * resolves when the first request is over, whatever came of it.
 *
 * Every tab of the console does this for the login it was opened with, and
 * they share one cookie: once another tab has logged out, or in as somebody
 * else, the stored token is no longer this one, and renewing would bring
 * back the cookie of a login that has ended.
 */
export const keepFileSession = (token: string) => {
  const renew = () =>
    storedToken() === token ? openFileSession(token) : Promise.resolve();
  const timer = setInterval(renew, FILE_SESSION_RENEW_MS);
  // timers do not run while the computer sleeps
  const onVisible = () => {
    if (!document.hidden) void renew();
  };
  document.addEventListener('visibilitychange', onVisible);
  return {
    ready: renew(),
    stop: () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    },
  };
};

/** Ends the cookie at logout; call it while the token is still stored. */
export const closeFileSession = () => {
  const token = storedToken();
  if (token) void request('DELETE', token);
};
