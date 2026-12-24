// Error-toast rules shared by the generated request clients
// (src/request/httpClient.ts and src/request/pro/httpClient.ts, both rendered
// from api-templates/http-client.ejs). Kept free of UI imports so it can be
// unit tested in Node.
import type { Submission } from './writeGuard';

declare module 'axios' {
  interface AxiosRequestConfig {
    /**
     * Do not show a toast when the backend has no such route (see
     * isRouteNotFound). Other errors are still shown.
     */
    silentRouteNotFound?: boolean;
    /**
     * Business error codes (HTTP 200, success=false) the caller handles
     * itself, e.g. 40009 (the draft was changed by someone else): no toast,
     * the rejected value is the response body ({ code, message, data }).
     */
    silentErrorCodes?: number[];
    /**
     * Set by writeGuard: the toast when no answer says whether the write was
     * carried out. A page that says so itself passes '' for none; a 5xx with
     * a message of the backend is still shown (see isUnanswered).
     */
    unknownOutcomeText?: string;
    /**
     * Set by writeGuard for another try: the toast when the first one turns
     * out to have been carried out. '' for none.
     */
    alreadyDoneText?: string;
    /** Set by writeGuard: called when the answer was given before. */
    onReplayed?: () => void;
    /** Of a page that offers "再试一次" itself, see writeGuard. */
    submission?: Submission;
  }
}

export const NOT_IMPLEMENTED_MESSAGE = '当前部署没有这项功能';
export const DEFAULT_ERROR_MESSAGE = '网络异常';

type ErrorResponse = {
  status?: number;
  statusText?: string;
  data?: unknown;
};

type RequestError = {
  code?: string;
  config?: {
    url?: string;
    silentRouteNotFound?: boolean;
    unknownOutcomeText?: string;
  };
  response?: ErrorResponse;
};

const bodyMessage = (data: unknown): string => {
  if (data && typeof data === 'object' && 'message' in data) {
    const msg = (data as { message?: unknown }).message;
    if (typeof msg === 'string') return msg;
  }
  return '';
};

/**
 * True when the backend has no route for the request. The backend (echo)
 * answers an unregistered path with HTTP 404 and exactly
 * {"message":"Not Found"}. Handlers never use HTTP 404 for business errors:
 * "record not found" and the like are HTTP 200 with success=false, so they
 * are not matched here.
 */
export const isRouteNotFound = (response?: ErrorResponse): boolean =>
  response?.status === 404 && bodyMessage(response.data) === 'Not Found';

/**
 * Endpoints under /api/pro and /share/pro. This repository implements some of
 * them (WeCom login, prompts, user groups, ...); the others are the ones a
 * route-not-found can only mean "not part of this deployment" for.
 */
export const isProPath = (url?: string): boolean =>
  /^\/(api|share)\/pro\//.test((url || '').split('?')[0]);

/**
 * Text for a business error (HTTP 200, success=false); null means no toast
 * because the caller handles this code (silentErrorCodes).
 */
export const businessErrorToastText = (
  body: unknown,
  config?: { silentErrorCodes?: number[] },
): string | null => {
  const code =
    body && typeof body === 'object' && 'code' in body
      ? (body as { code?: unknown }).code
      : undefined;
  if (typeof code === 'number' && config?.silentErrorCodes?.includes(code)) {
    return null;
  }
  return bodyMessage(body) || DEFAULT_ERROR_MESSAGE;
};

/**
 * No answer, or only the page of a gateway in between (502, 504): there is no
 * message of the backend to show.
 */
export const isUnanswered = (response?: ErrorResponse): boolean =>
  !response?.status ||
  (response.status >= 500 && !bodyMessage(response.data));

/** Text for a non-2xx response or transport error; null means no toast. */
export const errorToastText = (error: RequestError): string | null => {
  if (error.code === 'ERR_CANCELED') return null;
  const response = error.response;
  const own = error.config?.unknownOutcomeText;
  if (own !== undefined && isUnanswered(response)) return own || null;
  if (isRouteNotFound(response)) {
    if (error.config?.silentRouteNotFound) return null;
    if (isProPath(error.config?.url)) return NOT_IMPLEMENTED_MESSAGE;
  }
  // the backend explains itself in the body (e.g. 503 "企业微信暂时无法连接，
  // 请稍后再试"); the reason phrase is the fallback, and HTTP/2 has none
  return (
    bodyMessage(response?.data) || response?.statusText || DEFAULT_ERROR_MESSAGE
  );
};
