// The confirmation dialog of a change that lets more people see, open or
// ask about documents (backend code 40010). See utils/nodeAcl.
import { Modal, message } from '@ctzhian/ui';
import {
  type NodeACLImpact,
  WidenUnstableError,
  widenConfirmText,
  withWidenConfirm,
} from './nodeAcl';

export const askWidenConfirm = (
  impact: NodeACLImpact,
  text: (impact: NodeACLImpact) => string = widenConfirmText,
) =>
  new Promise<boolean>(resolve => {
    Modal.confirm({
      title: '访问范围会变大',
      content: text(impact),
      okText: '确认',
      onOk: () => resolve(true),
      onCancel: () => resolve(false),
    });
  });

/**
 * withWidenConfirm with this dialog (text: its content). When the impact
 * kept changing it tells the user to reload and returns done false, as
 * when declined; other errors are passed on (the request client already
 * showed them).
 */
export async function runWithWidenConfirm<T>(
  run: (confirmWiden?: string) => Promise<T>,
  text: (impact: NodeACLImpact) => string = widenConfirmText,
): Promise<{ done: boolean; value?: T }> {
  try {
    return await withWidenConfirm(run, impact => askWidenConfirm(impact, text));
  } catch (err) {
    if (!(err instanceof WidenUnstableError)) throw err;
    message.error(err.message);
    return { done: false };
  }
}
