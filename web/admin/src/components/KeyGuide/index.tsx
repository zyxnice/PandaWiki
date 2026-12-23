import { KEY_GUIDE, KeyKind } from '@/utils/apiKeys';
import { Box, Stack } from '@mui/material';

/**
 * which of the three keys is for what, shown wherever one of them is
 * managed; `current` is the one managed on that page
 */
const KeyGuide = ({ current }: { current: KeyKind }) => (
  <Stack
    gap={0.5}
    sx={{
      fontSize: 12,
      lineHeight: '20px',
      color: 'text.tertiary',
      bgcolor: 'background.paper3',
      borderRadius: '10px',
      px: 2,
      py: 1.5,
    }}
  >
    <Box>三种密钥各有各的用途，不能混用：</Box>
    {(Object.keys(KEY_GUIDE) as KeyKind[]).map(kind => {
      const { name, prefix, use, where } = KEY_GUIDE[kind];
      const here = kind === current;
      return (
        <Box key={kind} sx={{ color: here ? 'text.primary' : undefined }}>
          <Box component='span' sx={{ fontWeight: here ? 'bold' : undefined }}>
            {name}
          </Box>
          （{prefix} 开头{here ? '，在这里管理' : ''}）：{use}。
          {!here && `在“${where}”管理。`}
        </Box>
      );
    })}
  </Stack>
);

export default KeyGuide;
