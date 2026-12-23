'use client';
import { getShareV1NodeDetail, getShareV1NodeList } from '@/request/ShareNode';
import { V1NodeDetailResp } from '@/request/types';
import { Box, Stack } from '@mui/material';
import { useEffect, useState } from 'react';
import { useParams } from 'next/navigation';
import { useWrapContext } from '..';
import LoadingEditorWrap from './Loading';
import EditorWrap from './Wrap';

const Edit = () => {
  const { id = '' } = useParams();
  const { setNodeDetail, nodeDetail } = useWrapContext();
  const [loading, setLoading] = useState(true);
  const [detail, setDetail] = useState<V1NodeDetailResp | null>(nodeDetail);

  const getDetail = () => {
    setLoading(true);
    // @ts-expect-error 类型错误
    getShareV1NodeDetail({
      id: id[0] as string,
    })
      .then(res => {
        setDetail(res as V1NodeDetailResp);
        setNodeDetail(res as V1NodeDetailResp);
        setTimeout(() => {
          window.scrollTo({ top: 0, behavior: 'smooth' });
        }, 0);
      })
      .finally(() => {
        setLoading(false);
      });
  };

  useEffect(() => {
    if (id) {
      getDetail();
    } else {
      // 新建不用读原文，先取一次目录：需要登录的站点在动笔之前就去登录
      getShareV1NodeList({ isAlert: false })
        .catch(() => {})
        .finally(() => setLoading(false));
    }
  }, [id]);

  if (id && !loading && detail?.type !== 2) {
    return (
      <Stack
        alignItems='center'
        justifyContent='center'
        sx={{ height: '100vh', color: 'text.secondary' }}
      >
        {detail?.type === 1
          ? '这是文件夹，只能修改文档'
          : '文档不存在，或没有访问权限'}
      </Stack>
    );
  }

  return (
    <Box
      sx={{
        position: 'relative',
        flexGrow: 1,
        /* Give a remote user a caret */
        '& .collaboration-carets__caret': {
          borderLeft: '1px solid #fff',
          borderRight: '1px solid #fff',
          marginLeft: '-1px',
          marginRight: '-1px',
          pointerEvents: 'none',
          position: 'relative',
          wordBreak: 'normal',
        },
        /* Render the username above the caret */
        '& .collaboration-carets__label': {
          borderRadius: '0 3px 3px 3px',
          color: '#fff',
          fontSize: '12px',
          fontStyle: 'normal',
          fontWeight: '600',
          left: '-1px',
          lineHeight: 'normal',
          padding: '0.1rem 0.3rem',
          position: 'absolute',
          top: '1.4em',
          userSelect: 'none',
          whiteSpace: 'nowrap',
        },
      }}
    >
      {loading ? <LoadingEditorWrap /> : <EditorWrap detail={detail!} />}
    </Box>
  );
};

export default Edit;
