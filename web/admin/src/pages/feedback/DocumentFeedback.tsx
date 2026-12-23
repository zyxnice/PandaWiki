import NoData from '@/assets/images/nodata.png';
import { tableSx } from '@/constant/styles';
import {
  deleteDocumentFeedback,
  DocumentFeedbackItem,
  getDocumentFeedbackList,
} from '@/request/documentFeedback';
import { useAppSelector } from '@/store';
import { Ellipsis, message, Modal, Table } from '@ctzhian/ui';
import { Box, Button, ButtonBase, Chip, Stack } from '@mui/material';
import dayjs from 'dayjs';
import { useCallback, useEffect, useRef, useState } from 'react';
import SelectionBar, { SELECTION_BAR_HEIGHT } from './SelectionBar';
import { useSiteUrl } from './useSiteUrl';

/** The reader's text as typed: plain text, line breaks kept. */
const plainTextSx = {
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
} as const;

/** What readers report about documents (not the feedback on AI answers). */
const DocumentFeedback = () => {
  const { kb_id = '' } = useAppSelector(state => state.config);
  const siteUrl = useSiteUrl(kb_id);
  const [data, setData] = useState<DocumentFeedbackItem[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  // kb_id is part of the query: the filter never outlives its knowledge base
  const [query, setQuery] = useState({ kb_id, page: 1, per_page: 20 });
  const [doc, setDoc] = useState<{ id: string; name: string } | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const lastRequest = useRef(0);

  useEffect(() => {
    setDoc(null);
    setQuery(prev =>
      prev.kb_id === kb_id ? prev : { ...prev, kb_id, page: 1 },
    );
  }, [kb_id]);

  const load = useCallback(async () => {
    if (!query.kb_id) return;
    const request = ++lastRequest.current;
    setLoading(true);
    try {
      const res = await getDocumentFeedbackList({
        ...query,
        ...(doc && { node_id: doc.id }),
      });
      if (request !== lastRequest.current) return;
      const pages = Math.max(1, Math.ceil(res.total / query.per_page));
      if (query.page > pages) {
        // the rows of the last page were deleted
        setQuery(prev => ({ ...prev, page: pages }));
        return;
      }
      setData(res.data);
      setTotal(res.total);
      setSelected([]);
    } catch {
      // the request client has shown the error
    } finally {
      if (request === lastRequest.current) setLoading(false);
    }
  }, [query, doc]);

  useEffect(() => {
    load();
  }, [load]);

  const showDocument = (next: { id: string; name: string } | null) => {
    setDoc(next);
    setQuery(prev => ({ ...prev, page: 1 }));
  };

  const remove = (ids: string[]) => {
    Modal.confirm({
      title: '删除文档反馈',
      content: `确定要删除${ids.length > 1 ? `选中的 ${ids.length} 条` : '这条'}文档反馈吗？删除后不能恢复。`,
      okText: '删除',
      okButtonProps: { color: 'error' },
      cancelButtonProps: { color: 'primary' },
      onOk: () =>
        deleteDocumentFeedback({ kb_id, ids }).then(
          () => {
            message.success('删除成功');
            load();
          },
          // refused (someone else deleted one of them): show what is left
          () => load(),
        ),
    });
  };

  const columns = [
    {
      dataIndex: 'node_name',
      title: '文档',
      width: 240,
      render: (name: string, record: DocumentFeedbackItem) => (
        <Box>
          {record.node_deleted ? (
            <Stack direction='row' alignItems='center' gap={1}>
              <Ellipsis>{name || '未知文档'}</Ellipsis>
              <Chip label='已删除' size='small' />
            </Stack>
          ) : (
            <Ellipsis
              className={siteUrl ? 'primary-color' : undefined}
              sx={siteUrl ? { cursor: 'pointer' } : undefined}
              onClick={() => {
                if (siteUrl) {
                  window.open(`${siteUrl}/node/${record.node_id}`, '_blank');
                }
              }}
            >
              {name}
            </Ellipsis>
          )}
          {!doc && (
            <ButtonBase
              disableRipple
              sx={{ color: 'text.tertiary', fontSize: 12 }}
              onClick={() => showDocument({ id: record.node_id, name })}
            >
              只看该文档
            </ButtonBase>
          )}
        </Box>
      ),
    },
    {
      dataIndex: 'content',
      title: '反馈内容',
      render: (content: string, record: DocumentFeedbackItem) => (
        <Box sx={plainTextSx}>
          {content}
          {record.correction_suggestion && (
            <Box sx={{ color: 'text.tertiary', fontSize: 12, mt: 0.5 }}>
              修改建议：{record.correction_suggestion}
            </Box>
          )}
        </Box>
      ),
    },
    {
      dataIndex: 'info',
      title: '反馈人',
      width: 120,
      render: (info: DocumentFeedbackItem['info']) => (
        <Ellipsis>
          {info.user_name || (info.auth_user_id ? '未知用户' : '匿名用户')}
        </Ellipsis>
      ),
    },
    {
      dataIndex: 'ip_address',
      title: '来源 IP',
      width: 160,
      render: (address: DocumentFeedbackItem['ip_address']) => (
        <>
          <Box>{address?.ip}</Box>
          <Box sx={{ color: 'text.tertiary', fontSize: 12 }}>
            {address?.country === '中国'
              ? `${address.province}-${address.city}`
              : address?.country}
          </Box>
        </>
      ),
    },
    {
      dataIndex: 'created_at',
      title: '提交时间',
      width: 180,
      render: (time: string) => dayjs(time).format('YYYY-MM-DD HH:mm:ss'),
    },
    {
      dataIndex: 'opt',
      title: '操作',
      width: 80,
      render: (_: unknown, record: DocumentFeedbackItem) => (
        <ButtonBase
          disableRipple
          sx={{ color: 'error.main' }}
          onClick={() => remove([record.id])}
        >
          删除
        </ButtonBase>
      ),
    },
  ];

  const barsHeight =
    (doc ? SELECTION_BAR_HEIGHT : 0) +
    (selected.length ? SELECTION_BAR_HEIGHT : 0);

  return (
    <>
      {doc && (
        <Stack
          direction='row'
          alignItems='center'
          sx={{ height: SELECTION_BAR_HEIGHT, px: 3 }}
        >
          <Chip
            label={`文档：${doc.name || '未知文档'}`}
            onDelete={() => showDocument(null)}
            sx={{ maxWidth: 480 }}
          />
        </Stack>
      )}
      <SelectionBar count={selected.length} onClear={() => setSelected([])}>
        <Button size='small' color='error' onClick={() => remove(selected)}>
          批量删除
        </Button>
      </SelectionBar>
      <Table
        columns={columns}
        dataSource={data}
        rowKey='id'
        height={`calc(100vh - ${148 + barsHeight}px)`}
        size='small'
        sx={{
          overflow: 'hidden',
          ...tableSx,
          '.MuiTableContainer-root': {
            height: `calc(100vh - ${148 + 70 + barsHeight}px)`,
          },
        }}
        rowSelection={{
          selectedRowKeys: selected,
          onChange: keys => setSelected(keys as string[]),
        }}
        pagination={{
          total,
          page: query.page,
          pageSize: query.per_page,
          onChange: (page, per_page) =>
            setQuery(prev => ({ ...prev, page, per_page })),
        }}
        PaginationProps={{
          sx: {
            borderTop: '1px solid',
            borderColor: 'divider',
            p: 2,
            '.MuiSelect-root': {
              width: 100,
            },
          },
        }}
        renderEmpty={
          loading ? (
            <Box></Box>
          ) : (
            <Stack alignItems='center' sx={{ mt: 20 }}>
              <img src={NoData} width={174} alt='' />
              <Box>暂无文档反馈</Box>
            </Stack>
          )
        }
      />
    </>
  );
};

export default DocumentFeedback;
