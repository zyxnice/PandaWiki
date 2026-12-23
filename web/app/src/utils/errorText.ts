// What an error says to the reader, by its code. The error page and the title
// of the browser tab both use it, so that they cannot say different things.
// It only depends on the code: a document that does not exist and one the
// reader may not even know about have the same one (40004) and must stay
// indistinguishable.

export type PageError = { code?: number | string; message?: string };

const ERROR_TITLE: Record<string, string> = {
  40003: '无权限访问',
  403: '当前网站已关闭访问',
  40004: '页面不存在',
};

export const errorKey = (error?: PageError | null) =>
  String(error?.code ?? error?.message ?? '');

export const errorTitle = (error?: PageError | null) =>
  ERROR_TITLE[errorKey(error)] || '页面出错了';
