'use client';

import { alpha, IconButton, Tooltip } from '@mui/material';
import { IconALianjie5 } from '@panda-wiki/icons';
import dynamic from 'next/dynamic';
import { useState } from 'react';

// 点开才下载，不影响打开页面的速度
const ReaderMcpDialog = dynamic(() => import('./ReaderMcpDialog'), {
  ssr: false,
});

/** 顶栏的「连接 AI 工具」；只在 authInfo.mcp_reader_enabled 时显示 */
const ReaderMcpButton = () => {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Tooltip title='连接 AI 工具' arrow>
        <IconButton
          size='small'
          aria-label='连接 AI 工具'
          aria-haspopup='dialog'
          onClick={() => setOpen(true)}
        >
          <IconALianjie5
            sx={theme => ({
              color: alpha(theme.palette.text.primary, 0.65),
              fontSize: 24,
              '&:hover': { color: theme.palette.primary.main },
            })}
          />
        </IconButton>
      </Tooltip>
      {/* 关闭就整个移除，密钥不留在页面里 */}
      {open && <ReaderMcpDialog onClose={() => setOpen(false)} />}
    </>
  );
};

export default ReaderMcpButton;
