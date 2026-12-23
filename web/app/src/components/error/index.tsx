'use client';
import ErrorPng from '@/assets/images/500.png';
import NoPermissionImg from '@/assets/images/no-permission.png';
import NotFoundImg from '@/assets/images/404.png';
import BlockImg from '@/assets/images/block.png';
import { SxProps, Stack } from '@mui/material';
import Image from 'next/image';
import { useStore } from '@/provider';
import { errorKey, errorTitle } from '@/utils/errorText';

// 文字在 utils/errorText.ts，和标签页标题共用
const CODE_IMG: Record<string, typeof ErrorPng> = {
  40003: NoPermissionImg,
  403: BlockImg,
  40004: NotFoundImg,
};

export default function Error({
  sx,
  error,
  reset,
}: {
  error: Partial<Error> & { digest?: string } & { code?: number | string };
  reset?: () => void;
  sx?: SxProps;
}) {
  const { mobile } = useStore();
  const errorInfo = {
    title: errorTitle(error),
    img: CODE_IMG[errorKey(error)] || ErrorPng,
  };
  return (
    <Stack
      flex={1}
      sx={{
        height: '100%',
        ...(mobile && {
          width: '100%',
          marginLeft: 0,
        }),
        ...sx,
      }}
      justifyContent='center'
      alignItems='center'
    >
      <Image
        src={errorInfo.img.src}
        alt='404'
        width={380}
        height={255}
        style={{
          height: 'auto',
          ...(mobile && { width: 200 }),
        }}
      />
      <Stack
        gap={3}
        alignItems='center'
        sx={{ color: 'text.tertiary', fontSize: 14, mt: 3 }}
      >
        {errorInfo.title}
      </Stack>
    </Stack>
  );
}
