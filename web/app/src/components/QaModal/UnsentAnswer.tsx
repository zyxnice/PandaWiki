// 没有发到服务器的提问在回答位置显示什么：问答弹窗和挂件共用。
import { Button, Stack, Typography } from '@mui/material';

/**
 * kind：failed 发送失败（onRetry 有值时可重试），stopped 发出前点了停止。
 * reason：failed 的原因，可为空。
 */
const UnsentAnswer = ({
  kind,
  reason,
  onRetry,
}: {
  kind: 'failed' | 'stopped';
  reason?: string;
  onRetry?: () => void;
}) => {
  if (kind === 'stopped')
    return (
      <Typography variant='body2' sx={{ color: 'text.tertiary' }}>
        已停止，问题未发送
      </Typography>
    );
  return (
    <Stack direction='row' alignItems='center' gap={1} flexWrap='wrap'>
      <Typography variant='body2' sx={{ color: 'error.main' }}>
        发送失败，请重试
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
