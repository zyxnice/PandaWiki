// Error-toast rules shared by the generated request clients
// (src/request/httpClient.ts and src/request/pro/httpClient.ts, both rendered
// from api-templates/http-client.ejs). Kept free of UI imports so it can be
// unit tested in Node.

declare module 'axios' {
  interface AxiosRequestConfig {
    /**
     * Do not show a toast when the backend has no such route (see
     * isRouteNotFound). Other errors are still shown.
     */
    silentRouteNotFound?: boolean;
  }
}

export const PRO_ONLY_MESSAGE = '该功能仅商业版提供';
export const DEFAULT_ERROR_MESSAGE = '网络异常';

type ErrorResponse = {
  status?: number;
  statusText?: string;
  data?: unknown;
};

type RequestError = {
  code?: string;
  config?: { url?: string; silentRouteNotFound?: boolean };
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
 * Endpoints served only by the commercial backend: everything under
 * /api/pro and /share/pro, plus the license endpoint. (The fork's own WeCom
 * login lives under /share/pro/v1/auth and is registered, so it never hits
 * the route-not-found branch.)
 */
export const isProOnlyPath = (url?: string): boolean => {
  const path = (url || '').split('?')[0];
  return (
    /^\/(api|share)\/pro\//.test(path) || path === '/api/v1/license'
  );
};

/** Text for a non-2xx response or transport error; null means no toast. */
export const errorToastText = (error: RequestError): string | null => {
  if (error.code === 'ERR_CANCELED') return null;
  const response = error.response;
  if (isRouteNotFound(response)) {
    if (error.config?.silentRouteNotFound) return null;
    if (isProOnlyPath(error.config?.url)) return PRO_ONLY_MESSAGE;
  }
  // the backend explains itself in the body (e.g. 503 "企业微信暂时无法连接，
  // 请稍后再试"); the reason phrase is the fallback, and HTTP/2 has none
  return (
    bodyMessage(response?.data) ||
    response?.statusText ||
    DEFAULT_ERROR_MESSAGE
  );
};
