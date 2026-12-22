// A time limit on a request that only runs while nothing happens: every
// upload or download progress event starts the wait again. A large body on
// a slow connection keeps going as long as it moves; a request that hangs
// (no progress, no answer) fails after idleMs. Once the body is sent (which
// the browser may report at once for a small one) the server has idleMs to
// answer. There is no limit on the total time. Kept free of UI imports so it
// can be unit tested in Node (tests/draft-save-timeout.test.mjs).

/** The request made no progress and got no answer for the whole wait. */
export class IdleTimeoutError extends Error {
  constructor(ms: number) {
    super(`no progress for ${ms}ms`);
    this.name = 'IdleTimeoutError';
  }
}

export const isIdleTimeout = (err: unknown): err is IdleTimeoutError =>
  !!err &&
  typeof err === 'object' &&
  (err as { name?: unknown }).name === 'IdleTimeoutError';

/** What the request has to use: the abort signal and the progress hooks. */
export type IdleTimeoutHooks = {
  signal: AbortSignal;
  onUploadProgress: () => void;
  onDownloadProgress: () => void;
};

export type IdleTimers = {
  setTimeout: (fn: () => void, ms: number) => unknown;
  clearTimeout: (handle: unknown) => void;
};

const defaultTimers: IdleTimers = {
  setTimeout: (fn, ms) => setTimeout(fn, ms),
  clearTimeout: handle => clearTimeout(handle as ReturnType<typeof setTimeout>),
};

/**
 * Runs request with an idle limit: rejects with IdleTimeoutError (and aborts
 * the request) when idleMs pass without progress or an answer. Its own
 * errors are passed on as they are.
 */
export const withIdleTimeout = <T>(
  request: (hooks: IdleTimeoutHooks) => Promise<T>,
  idleMs: number,
  timers: IdleTimers = defaultTimers,
): Promise<T> =>
  new Promise<T>((resolve, reject) => {
    const controller = new AbortController();
    let done = false;
    let timer: unknown = null;
    const stop = () => {
      done = true;
      if (timer !== null) timers.clearTimeout(timer);
      timer = null;
    };
    const wait = () => {
      if (done) return;
      if (timer !== null) timers.clearTimeout(timer);
      timer = timers.setTimeout(() => {
        if (done) return;
        stop();
        controller.abort();
        reject(new IdleTimeoutError(idleMs));
      }, idleMs);
    };
    wait();
    let running: Promise<T>;
    try {
      running = request({
        signal: controller.signal,
        onUploadProgress: wait,
        onDownloadProgress: wait,
      });
    } catch (err) {
      stop();
      reject(err);
      return;
    }
    running.then(
      value => {
        if (done) return;
        stop();
        resolve(value);
      },
      err => {
        if (done) return;
        stop();
        reject(err);
      },
    );
  });
