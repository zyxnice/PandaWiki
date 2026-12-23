// Stand-in for @ctzhian/ui in the tests: records toasts; Modal.confirm
// answers with globalThis.__confirmAnswer (default yes) and records the
// dialog.
const push = type => text => globalThis.__toasts.push([type, text]);

export const message = {
  error: push('error'),
  success: push('success'),
  warning: push('warning'),
  info: push('info'),
};

export const Modal = {
  confirm: opts => {
    (globalThis.__confirms ||= []).push(opts);
    if (globalThis.__confirmAnswer === false) opts.onCancel?.();
    else opts.onOk?.();
  },
};
