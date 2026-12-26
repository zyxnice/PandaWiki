import LoadingIcon from '@/assets/images/loading.png';
import { alpha, Box, Stack } from '@mui/material';
import Image from 'next/image';
import type { KeyboardEvent, MouseEvent } from 'react';
import { AnswerStatus } from './constant';

interface ChatLoadingProps {
  thinking: keyof typeof AnswerStatus;
  /**
   * 停止：鼠标、触摸点击，或聚焦后按回车、空格。detail 是连击的第几下，
   * 键盘为 0
   */
  onClick?: (detail: number) => void;
}

const ChatLoading = ({ thinking, onClick }: ChatLoadingProps) => {
  return (
    <Stack
      direction={onClick ? 'row-reverse' : 'row'}
      alignItems={'center'}
      gap={1}
      sx={{
        color: 'text.tertiary',
        fontSize: 12,
      }}
      {...(onClick && {
        role: 'button',
        tabIndex: 0,
        'aria-label': '停止回答',
        onClick: (event: MouseEvent) => onClick(event.detail),
        onKeyDown: (event: KeyboardEvent) => {
          if (event.key !== 'Enter' && event.key !== ' ') return;
          // 空格不要滚动页面，回车不要再触发别的
          event.preventDefault();
          if (!event.repeat) onClick(0);
        },
      })}
    >
      <Stack
        direction={onClick ? 'row-reverse' : 'row'}
        alignItems={'center'}
        sx={{ position: 'relative' }}
      >
        <Image
          src={LoadingIcon.src}
          alt='loading'
          width={20}
          height={20}
          style={{ animation: 'loadingRotate 1s linear infinite' }}
        />
        <Box
          sx={{
            width: 6,
            height: 6,
            bgcolor: 'primary.main',
            borderRadius: '1px',
            position: 'absolute',
            top: 7,
            left: 7,
          }}
        ></Box>
      </Stack>
      <Box
        sx={theme => ({
          lineHeight: 1,
          color: alpha(theme.palette.text.primary, 0.5),
        })}
      >
        {AnswerStatus[thinking]}
      </Box>
    </Stack>
  );
};

export default ChatLoading;
