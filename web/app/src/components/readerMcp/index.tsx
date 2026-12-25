'use client';

import { message } from '@ctzhian/ui';
import { alpha, CircularProgress, IconButton, Tooltip } from '@mui/material';
import { IconALianjie5 } from '@panda-wiki/icons';
import {
  createContext,
  useContext,
  useState,
  type ComponentType,
  type ReactNode,
} from 'react';

const ReaderMcpContext = createContext({ loading: false, open: () => {} });

/**
 * 「连接 AI 工具」弹窗。放在根布局里：窗口宽度变化时电脑和手机布局整个互换，
 * 顶栏会重建，弹窗跟着顶栏的话，刚建好的密钥就没有了。
 */
export const ReaderMcpProvider = ({ children }: { children: ReactNode }) => {
  const [Dialog, setDialog] = useState<ComponentType<{
    onClose: () => void;
  }> | null>(null);
  const [loading, setLoading] = useState(false);

  // 点开才下载，不影响打开页面的速度
  const open = async () => {
    if (loading) return;
    setLoading(true);
    try {
      const { default: ReaderMcpDialog } = await import('./ReaderMcpDialog');
      setDialog(() => ReaderMcpDialog);
    } catch {
      message.error('没有打开，请刷新页面再试');
    } finally {
      setLoading(false);
    }
  };

  return (
    <ReaderMcpContext.Provider value={{ loading, open }}>
      {children}
      {/* 关闭就整个移除，密钥不留在页面里 */}
      {Dialog && <Dialog onClose={() => setDialog(null)} />}
    </ReaderMcpContext.Provider>
  );
};

/** 顶栏的「连接 AI 工具」；只在 authInfo.mcp_reader_enabled 时显示 */
const ReaderMcpButton = () => {
  const { loading, open } = useContext(ReaderMcpContext);
  return (
    <Tooltip title='连接 AI 工具' arrow>
      <IconButton
        size='small'
        aria-label='连接 AI 工具'
        aria-haspopup='dialog'
        aria-busy={loading}
        onClick={open}
      >
        {loading ? (
          <CircularProgress size={24} aria-label='正在打开' />
        ) : (
          <IconALianjie5
            sx={theme => ({
              color: alpha(theme.palette.text.primary, 0.65),
              fontSize: 24,
              '&:hover': { color: theme.palette.primary.main },
            })}
          />
        )}
      </IconButton>
    </Tooltip>
  );
};

export default ReaderMcpButton;
