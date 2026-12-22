// Stand-in for @ctzhian/ui in tests/request-errors.test.mjs: records toasts.
const push = type => text => globalThis.__toasts.push([type, text]);

export const message = {
  error: push('error'),
  success: push('success'),
  warning: push('warning'),
  info: push('info'),
};
