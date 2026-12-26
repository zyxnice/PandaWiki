// 服务器没有记下的提问在回答位置显示什么：问答弹窗和挂件共用。
import { Button, Stack, Typography } from '@mui/material';

/**
 * 服务器没有记下的提问。failed：发送失败；stopped：验证、上传时点了停止，
 * 问题没有发出；stoppedSent：提问已发出，服务器还没确认收到（message_id）
 * 时点了停止，请求随之取消。
 */
export type UnsentKind = 'failed' | 'stopped' | 'stoppedSent';

/**
 * kind 见 UnsentKind。reason：failed 的原因，可为空。onRetry：可以重试时有值
 * （最后一条、没有在进行的提问）；没有时不再叫人重试，只写“发送失败”。
 */
const UnsentAnswer = ({
  kind,
  reason,
  onRetry,
}: {
  kind: UnsentKind;
  reason?: string;
  onRetry?: () => void;
}) => {
  if (kind !== 'failed')
    return (
      <Typography variant='body2' sx={{ color: 'text.tertiary' }}>
        {kind === 'stopped' ? '已停止，问题未发送' : '已停止'}
      </Typography>
    );
  return (
    <Stack direction='row' alignItems='center' gap={1} flexWrap='wrap'>
      <Typography variant='body2' sx={{ color: 'error.main' }}>
        {onRetry ? '发送失败，请重试' : '发送失败'}
      </Typography>
      {reason && (
        <Typography variant='body2' sx={{ color: 'text.tertiary' }}>
          （{reason}）
        </Typography>
      )}
      {onRetry && (
        <Button size='small' variant='outlined' onClick={onRetry}>
          重试
        </Button>
      )}
    </Stack>
  );
};

export default UnsentAnswer;
