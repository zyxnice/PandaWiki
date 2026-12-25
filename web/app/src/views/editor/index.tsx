'use client';
import { useStore } from '@/provider';
import { postContributeSubmit } from '@/request/contribute';
import { V1NodeDetailResp } from '@/request/types';
import { message } from '@ctzhian/ui';
import { Box, Stack, Typography, useMediaQuery } from '@mui/material';
import { useParams } from 'next/navigation';
import { createContext, useContext, useEffect, useState } from 'react';
import Edit from './edit';

export interface WrapContext {
  catalogOpen: boolean;
  setCatalogOpen: (open: boolean) => void;
  nodeDetail: V1NodeDetailResp | null;
  setNodeDetail: (detail: V1NodeDetailResp) => void;
  /** 提交审核；失败时 reject，编辑内容保留 */
  onSave: (
    content: string,
    reason: string,
    token: string,
    contentType?: 'html' | 'md',
    parentId?: string,
  ) => Promise<void>;
  saveLoading: boolean;
}

const WrapContext = createContext<WrapContext | undefined>(undefined);

export const useWrapContext = () => {
  const context = useContext(WrapContext);
  if (!context) {
    throw new Error('useWrapContext must be used within a WrapContextProvider');
  }
  return context;
};

const DocEditor = () => {
  const { id } = useParams();
  const { kbDetail } = useStore();
  const isWideScreen = useMediaQuery('(min-width:1400px)');
  const [saveLoading, setSaveLoading] = useState(false);
  const [nodeDetail, setNodeDetail] = useState<V1NodeDetailResp | null>(
    id
      ? null
      : {
          name: '',
          content: '',
        },
  );
  const [catalogOpen, setCatalogOpen] = useState(true);

  const onSave = (
    content: string,
    reason: string,
    token: string,
    contentType?: 'html' | 'md',
    parentId?: string,
  ) => {
    setSaveLoading(true);
    const submitted = postContributeSubmit({
      node_id: id ? id[0] : undefined,
      // 详情返回的 id 是所读版本的 id，审核时用它判断原文是否改过
      base_release_id: id ? nodeDetail?.id : undefined,
      parent_id: id ? undefined : parentId,
      name: nodeDetail!.name,
      content,
      type: id ? 'edit' : 'add',
      reason,
      emoji: nodeDetail?.meta?.emoji,
      captcha_token: token,
      content_type: contentType || 'html',
    });
    submitted.catch(error => {
      setSaveLoading(false);
      // 其他错误由请求封装提示
      if (error?.code === 401) {
        message.error(
          '登录已过期，内容已保留。请在新的标签页重新登录，再回到这里提交',
        );
      }
    });
    return submitted.then(() => {
      message.success('提交成功，等待审核，即将关闭页面');
      setTimeout(() => {
        setSaveLoading(false);
        try {
          // 优先尝试直接关闭当前窗口
          window.close();
          // 若浏览器阻止关闭，则尽量离开当前页
          setTimeout(() => {
            // 仍未关闭时，尝试回退；若无历史则跳首页
            if (history.length > 1) {
              history.back();
            } else {
              // 某些浏览器可通过替换为 _self 再关闭
              try {
                window.open('', '_self');
                window.close();
              } catch {}
              // 最终兜底：跳转到首页
              setTimeout(() => {
                if (!document.hidden) {
                  window.location.href = '/';
                }
              }, 50);
            }
          }, 0);
        } catch {}
      }, 3000);
    });
  };

  useEffect(() => {
    setCatalogOpen(isWideScreen);
  }, [isWideScreen]);

  if (!kbDetail?.settings?.contribute_settings?.is_enable) {
    return (
      <Stack
        alignItems='center'
        justifyContent='center'
        sx={{ height: '100vh', bgcolor: 'background.default' }}
      >
        <Typography sx={{ color: 'text.secondary' }}>
          {kbDetail?.settings?.contribute_needs_login
            ? '投稿需要先登录，这个知识库没有开启登录，暂时不能投稿'
            : '没有开启文档贡献'}
        </Typography>
      </Stack>
    );
  }

  return (
    <Stack
      direction='row'
      sx={{ color: 'text.primary', bgcolor: 'background.default' }}
    >
      <Box sx={{ flexGrow: 1 }}>
        <WrapContext.Provider
          value={{
            catalogOpen,
            setCatalogOpen,
            nodeDetail,
            setNodeDetail,
            onSave,
            saveLoading,
          }}
        >
          <Edit />
        </WrapContext.Provider>
      </Box>
    </Stack>
  );
};

export default DocEditor;
