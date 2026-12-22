import { Box, Button, Stack } from '@mui/material';

/**
 * Shown instead of the console when loading the signed-in account fails
 * with 503: the backend could not reach WeCom to re-check a WeCom account.
 * The token is kept (only 401 signs out); retrying loads the console again.
 */
const StartupUnavailable = ({ onRetry }: { onRetry: () => void }) => (
  <Stack
    alignItems='center'
    justifyContent='center'
    gap={2}
    sx={{ minHeight: '100vh', bgcolor: 'background.paper2' }}
  >
    <Box sx={{ fontSize: 20, fontWeight: 'bold' }}>企业微信暂时无法连接</Box>
    <Box sx={{ fontSize: 14, color: 'text.secondary' }}>
      登录状态已保留，请稍后重试。
    </Box>
    <Button variant='contained' onClick={onRetry}>
      重试
    </Button>
  </Stack>
);

export default StartupUnavailable;
