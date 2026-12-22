// The one way to leave for the login page when the login expired (HTTP 401
// from any request client). Kept free of React and UI imports so it can be
// unit tested in Node (tests/draft-session.test.mjs).
//
// - Runs once: later 401s (requests already in flight, autosaves) neither
//   navigate again nor fire more requests through the hooks.
// - Before navigating, the hooks run (the editor writes what is not saved to
//   the local backup), bounded by a timeout so a stuck hook never keeps the
//   user on a page that can no longer save.

type Hook = () => unknown;

const hooks = new Set<Hook>();
let redirecting: Promise<void> | null = null;

/** Max wait for the hooks before navigating anyway. */
export const LOGIN_REDIRECT_HOOK_TIMEOUT = 2000;

/** Registers work to finish before the login redirect; returns the unregister. */
export const onBeforeLoginRedirect = (hook: Hook) => {
  hooks.add(hook);
  return () => {
    hooks.delete(hook);
  };
};

/** True once the login expired: no more saves, no "leave page?" prompt. */
export const isRedirectingToLogin = () => redirecting !== null;

const navigate = () => {
  localStorage.removeItem('panda_wiki_token');
  window.location.href = window.__BASENAME__ + '/login';
};

export const redirectToLogin = (): Promise<void> => {
  if (redirecting) return redirecting;
  const pending = [...hooks];
  if (pending.length === 0) {
    // nothing to keep: leave right away
    navigate();
    redirecting = Promise.resolve();
    return redirecting;
  }
  redirecting = (async () => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    await Promise.race([
      Promise.allSettled(pending.map(hook => Promise.resolve().then(hook))),
      new Promise(resolve => {
        timer = setTimeout(resolve, LOGIN_REDIRECT_HOOK_TIMEOUT);
      }),
    ]);
    clearTimeout(timer);
    navigate();
  })();
  return redirecting;
};

/** For tests: forget a redirect and every hook. */
export const resetLoginRedirect = () => {
  redirecting = null;
  hooks.clear();
};
