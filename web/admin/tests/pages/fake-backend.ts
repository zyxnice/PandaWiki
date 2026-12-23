// A server for test pages: requests that read are answered at once, requests
// that change something wait until the test answers them. Below the real
// request client, so its handling of answers is part of the test.
import dayjs from 'dayjs';
import duration from 'dayjs/plugin/duration';
import relativeTime from 'dayjs/plugin/relativeTime';

// as main.tsx does
dayjs.extend(duration);
dayjs.extend(relativeTime);

export type Request = { method: string; path: string; body?: unknown };

/** requests that change something, in the order they were sent */
export let changes: Request[] = [];
let waiting: ((status: number, reply: unknown) => void)[] = [];
let read: (path: string, query: URLSearchParams) => unknown = () => [];

/** what reading requests get, by path */
export const answerReads = (f: typeof read) => (read = f);
export const forget = () => (changes = []);

export const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

/** answers all changes on their way */
export const answer = async (status: number, reply: unknown) => {
  const now = waiting;
  waiting = [];
  now.forEach(send => send(status, reply));
  await sleep(300);
};
export const succeed = (data: unknown = {}) =>
  answer(200, { success: true, data });
export const fail = () =>
  answer(500, { success: false, message: 'server error' });

// just enough of XMLHttpRequest for axios
class FakeXHR extends EventTarget {
  status = 0;
  statusText = '';
  readyState = 0;
  responseType = '';
  response = '';
  responseText = '';
  upload = new EventTarget();
  onloadend: (() => void) | null = null;
  private method = '';
  private url = new URL('http://backend');
  open(method: string, url: string) {
    this.method = method.toUpperCase();
    this.url = new URL(url, 'http://backend');
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  abort() {}
  send(body?: string) {
    const reply = (status: number, answer: unknown) => {
      this.response = this.responseText = JSON.stringify(answer);
      this.status = status;
      this.readyState = 4;
      this.onloadend?.();
    };
    const { pathname, searchParams } = this.url;
    if (this.method === 'GET') {
      const data = read(pathname, searchParams);
      setTimeout(() => reply(200, { success: true, data }));
      return;
    }
    changes.push({
      method: this.method,
      path: pathname,
      body: body && JSON.parse(body),
    });
    waiting.push(reply);
  }
}

/**
 * replaces what a blank page does not have, and the network
 * @param stored what localStorage has, e.g. the login of the account
 */
export const startBackend = (stored: Record<string, string> = {}) => {
  Object.defineProperty(window, 'localStorage', {
    value: {
      getItem: (key: string) => stored[key] ?? null,
      setItem: () => {},
      removeItem: () => {},
    },
  });
  window.XMLHttpRequest = FakeXHR as unknown as typeof XMLHttpRequest;
};

/** types into a field, past React's own value property */
export const type = async (
  input: HTMLInputElement | HTMLTextAreaElement,
  text: string,
) => {
  Object.getOwnPropertyDescriptor(
    Object.getPrototypeOf(input),
    'value',
  )!.set!.call(input, text);
  input.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(50);
};
