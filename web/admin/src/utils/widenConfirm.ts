// The confirmation dialog of a change that lets more people see, open or
// ask about documents (backend code 40010). See utils/nodeAcl.
import { Modal } from '@ctzhian/ui';
import { type NodeACLImpact, widenConfirmText } from './nodeAcl';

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
