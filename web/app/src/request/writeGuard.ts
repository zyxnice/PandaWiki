// Keeps a write from being carried out twice, for every request that goes
// through the generated clients (httpClient.ts and pro/httpClient.ts, rendered
// from api-templates/http-client.ejs); pages need not do anything.
//
// - The same write again while the first is on its way (double click, Enter
//   after a click) is not sent: both callers get the one result.
// - A write whose outcome is unknown (connection lost, timeout) is sent with
//   the same Idempotency-Key when it is submitted again, and the backend
//   answers what it answered before (backend/middleware/idempotency.go,
//   docs/adr/ADR-0001-idempotency-key.md). Whether what was created has been
//   edited or removed meanwhile, so that the same again is meant, is for the
//   backend to find out: that may have happened in another tab.
// - A page that offers "再试一次" itself says that it means the submission it
//   made before, not the same again (Submission).
// - Once a write was answered, the same one again is meant and is sent.
//
// The admin console and the web app have the same copy of this file
// (web/admin/tests/write-requests.test.mjs).
import { v4 as uuidv4 } from 'uuid'; // crypto.randomUUID needs https

/**
 * The POSTs the backend carries out once per key: those that create something.
 * Checked against the backend by server/http/idempotency_web_test.go. Not
 * the ones that set a state: repeating them is harmless, while an old answer
 * would hide what was changed in between.
 */
export const ONCE_ROUTES = new Set([
  '/api/pro/v1/auth/group/create',
  '/api/pro/v1/contribute/audit',
  '/api/pro/v1/token/create',
  '/api/v1/knowledge_base',
  '/api/v1/knowledge_base/release',
  '/api/v1/knowledge_base/user/invite',
  '/api/v1/knowledge_base/user/invite/wecom',
  '/api/v1/knowledge_base/user/invite/wecom/batch',
  '/api/v1/mcp_token',
  '/api/v1/model',
  '/api/v1/nav/add',
  '/api/v1/node',
  '/api/v1/share_link',
  '/api/v1/user/create',
  '/share/pro/v1/contribute/submit',
  '/share/pro/v1/document/feedback',
  '/share/v1/comment',
  '/share/v1/mcp/key',
]);

const SAFE_TO_REPEAT = '网络中断，不确定是否已提交。可以再点一次，不会重复创建';
const OUTCOME_UNKNOWN = '网络中断，不确定这次操作是否完成。请先确认结果再重试';
const ALREADY_DONE = '上次其实已经提交成功，这次没有重复创建';

// shorter than the backend remembers an answer (1 hour)
const KEEP_KEY_MS = 50 * 60 * 1000;
const MAX_KEYS = 1000;
// the backend compares bodies up to 8 MB, those of readers up to 64 KB
// (idempotencyLimits); a character is at most 3 bytes
const MAX_CHARS = 2_500_000;
const MAX_READER_CHARS = 20_000;
// a reader submits a whole document: up to 3 MB, longer ones are refused and
// nothing is created (contributeMaxRequestBytes)
const DOCUMENT_ROUTE = '/share/pro/v1/contribute/submit';

type Params = {
  path: string;
  method?: string;
  signal?: unknown;
  cancelToken?: unknown;
  /** of a page that says this itself: its own text, '' for no toast */
  unknownOutcomeText?: string;
  alreadyDoneText?: string;
  submission?: Submission;
};

/** what the client adds to the request */
export type WriteExtra = {
  headers?: Record<string, string>;
  /** the toast when no answer says whether the write was carried out */
  unknownOutcomeText?: string;
  /** the toast when the answer was given before, see noteResponse */
  alreadyDoneText?: string;
  /** called when the answer was given before, for Submission.replayed */
  onReplayed?: () => void;
};

// What was submitted (it may contain a password or an API key) stays in the
// memory of this page: never in a storage or a log.
const inflight = new Map<string, Promise<unknown>>();
let last = ''; // the write that was sent last
type Key = { key: string; at: number };
const keys = new Map<string, Key>(); // on their way, or outcome unknown
let supported = false;

/**
 * One submission of a page that offers "再试一次" itself. The page passes {}
 * with the request, keeps the object and passes it again, with the same
 * content, for another try. That one has the same key, also when the same
 * content was submitted somewhere else meanwhile, and says that it is another
 * try: the backend then answers with what the first one created as long as
 * that exists, even if it was edited or moved since.
 */
export type Submission = {
  /** filled in when it is sent first */
  key?: Key;
  /** whether the backend recognised keys then */
  recognised?: boolean;
  /**
   * whether the answer it got in the end had been given before: nothing was
   * created now. Also possible the first time it is sent, when the same
   * content was submitted before without an answer.
   */
  replayed?: boolean;
};

/**
 * Tells what a successful response says about repeating.
 * @param extra of the request. Without alreadyDoneText the browser, not the
 *   user, sent the request again, as browsers do when a connection breaks down.
 * @returns a text to show when the answer was given before
 */
export const noteResponse = (
  header: (name: string) => unknown,
  {
    alreadyDoneText,
    onReplayed,
  }: Pick<WriteExtra, 'alreadyDoneText' | 'onReplayed'>,
): string | undefined => {
  supported = header('idempotency-supported') === '1';
  if (!header('idempotency-replayed')) return undefined;
  onReplayed?.();
  return alreadyDoneText;
};

/** The whole request as a text, null when it cannot be compared (files). */
const contentOf = (params: Params): string | null => {
  const content = {
    ...params,
    signal: undefined,
    cancelToken: undefined,
    unknownOutcomeText: undefined,
    alreadyDoneText: undefined,
    submission: undefined,
  };
  let comparable = true;
  try {
    const text = JSON.stringify(content, (name, value) => {
      // solved anew for every click; the backend ignores it as well
      if (name === 'captcha_token') return undefined;
      if (value && typeof value === 'object' && !Array.isArray(value)) {
        // File, FormData, a stream...: different ones look the same as JSON
        const proto = Object.getPrototypeOf(value);
        if (proto !== null && proto !== Object.prototype) comparable = false;
      }
      return value;
    });
    return comparable ? text : null;
  } catch {
    return null; // the client reports what it cannot send
  }
};

/**
 * No answer, or one that leaves open whether the write was carried out. The
 * clients reject with undefined or an Error when there was none.
 */
export const isOutcomeUnknown = (error: unknown): boolean =>
  !error ||
  typeof error !== 'object' ||
  error instanceof Error ||
  Number((error as { status?: unknown }).status) >= 500;

/**
 * Whether another try of it creates nothing a second time. Ask again before
 * it is sent: the backend may have been set back to an older one meanwhile.
 */
export const isRepeatable = ({ key, recognised }: Submission): boolean =>
  supported && !!recognised && !!key && Date.now() - key.at < KEEP_KEY_MS;

const keyFor = (content: string): Key => {
  const now = Date.now();
  for (const [k, { at }] of keys) if (now - at > KEEP_KEY_MS) keys.delete(k);
  const kept = keys.get(content);
  if (kept) return kept;
  if (keys.size >= MAX_KEYS) keys.delete(keys.keys().next().value!);
  const key = { key: uuidv4(), at: now };
  keys.set(content, key);
  return key;
};

/** @param send sends the request; called at most once */
export const guardWrite = <T>(
  params: Params,
  send: (extra: WriteExtra) => Promise<T>,
): Promise<T> => {
  const method = (params.method || 'GET').toUpperCase();
  const { path } = params;
  if (
    !/^(POST|PUT|PATCH|DELETE)$/.test(method) ||
    // on the server, requests of different readers would meet here
    typeof window === 'undefined'
  )
    return send({});
  const content = contentOf(params);
  const again = content !== null && content === last;
  last = content ?? '';
  if (content === null) return send({});

  const once =
    method === 'POST' &&
    ONCE_ROUTES.has(path) &&
    content.length <=
      (path.startsWith('/share/') && path !== DOCUMENT_ROUTE
        ? MAX_READER_CHARS
        : MAX_CHARS);
  const { submission } = params;
  // what one caller can cancel is not shared with another one, and another
  // try has a key of its own
  const cancellable = !!(params.signal || params.cancelToken || submission);
  if (!cancellable) {
    const same = inflight.get(content);
    // on, off, on: the last one is not the first one. Only what creates
    // something is the same however much was sent in between.
    if (same && (once || again)) return same as Promise<T>;
  }

  const extra: WriteExtra = {};
  const anotherTry = once && !!submission?.key;
  const retry = anotherTry || (once && keys.has(content));
  if (retry) extra.alreadyDoneText = params.alreadyDoneText ?? ALREADY_DONE;
  const key = once ? (submission?.key ?? keyFor(content)) : undefined;
  if (key)
    extra.headers = {
      'Idempotency-Key': key.key,
      ...(anotherTry && { 'Idempotency-Retry': '1' }),
    };
  if (submission && !anotherTry) {
    submission.key = key;
    submission.recognised = supported;
  }
  let replayed = false;
  if (submission) extra.onReplayed = () => (replayed = true);
  if (once || !cancellable)
    extra.unknownOutcomeText =
      params.unknownOutcomeText ??
      (once && supported ? SAFE_TO_REPEAT : OUTCOME_UNKNOWN);

  const done = () => {
    if (inflight.get(content) === run) inflight.delete(content);
  };
  // not the one of another submission of the same
  const forgetKey = () => {
    if (keys.get(content)?.key === key?.key) keys.delete(content);
  };
  // forgotten before the callers go on: what they send then is meant
  const run: Promise<T> = send(extra).then(
    value => {
      done();
      forgetKey();
      if (submission) submission.replayed = replayed;
      return value;
    },
    error => {
      done();
      // turned away on the way there (401, 429...): that says nothing about
      // the try before, which may have been carried out
      const open =
        isOutcomeUnknown(error) ||
        (retry && Number((error as { status?: unknown }).status) >= 400);
      if (!open) forgetKey();
      else if (key) keys.set(content, key);
      throw error;
    },
  );
  if (!cancellable) inflight.set(content, run);
  return run;
};
