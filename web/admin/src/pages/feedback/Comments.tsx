import { getApiV1Comment, postApiV1CommentDelete } from '@/request';
import { postCommentModerate } from '@/request/commentModerate';
import { DomainCommentListItem } from '@/request/types';

import NoData from '@/assets/images/nodata.png';
import { tableSx } from '@/constant/styles';
import { getBasePath } from '@/utils/getBasePath';
import { useAppSelector } from '@/store';
import {
  Box,
  Button,
  IconButton,
  Stack,
  Menu,
  MenuItem,
  useTheme,
  alpha,
  ButtonBase,
} from '@mui/material';
import { Ellipsis, Image, Table, Modal, message } from '@ctzhian/ui';
import { IconGengduo } from '@panda-wiki/icons';
import { isFeatureImplemented } from '@/constant/version';
import dayjs from 'dayjs';
import { useEffect, useState } from 'react';
import SelectionBar, { SELECTION_BAR_HEIGHT } from './SelectionBar';
import { useSiteUrl } from './useSiteUrl';

// 自定义状态标签组件
const StatusTag = ({ status }: { status: number }) => {
  const theme = useTheme();
  const getStatusConfig = (status: number) => {
    switch (status) {
      case 1:
        return {
          label: '已通过',
          bgColor: alpha(theme.palette.success.main, 0.8),
          textColor: theme.palette.text.secondary,
          borderColor: alpha(theme.palette.success.main, 0.0001),
        };
      case -1:
        return {
          label: '已拒绝',
          bgColor: alpha(theme.palette.error.main, 0.8),
          textColor: theme.palette.text.secondary,
          borderColor: alpha(theme.palette.error.main, 0.0001),
        };
      case 0:
      default:
        return {
          label: '待审核',
          bgColor: '#f8f9fa',
          textColor: theme.palette.text.secondary,
          borderColor: '#dee2e6',
        };
    }
  };

  const { label, bgColor, textColor, borderColor } = getStatusConfig(status);

  return (
    <Box
      sx={{
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        backgroundColor: bgColor,
        color: textColor,
        border: `1px solid ${borderColor}`,
        borderRadius: '4px',
        padding: '2px 4px',
        fontSize: '12px',
        fontWeight: 500,
        height: '20px',
        textAlign: 'center',
      }}
    >
      {label}
    </Box>
  );
};

const ActionMenu = ({
  record,
  onDeleteComment,
  onRejectComment,
  onApproveComment,
}: {
  record: DomainCommentListItem;
  onDeleteComment: (id: string) => void;
  onRejectComment: (id: string) => void;
  onApproveComment: (id: string) => void;
}) => {
  const [anchorEl, setAnchorEl] = useState<null | HTMLElement>(null);
  const open = Boolean(anchorEl);

  const handleClick = (event: React.MouseEvent<HTMLElement>) => {
    setAnchorEl(event.currentTarget);
  };

  const handleClose = () => {
    setAnchorEl(null);
  };

  const handleApprove = () => {
    onApproveComment(record.id!);
    handleClose();
  };

  const handleReject = () => {
    onRejectComment(record.id!);
    handleClose();
  };

  const handleDelete = () => {
    if (record.id) {
      onDeleteComment(record.id);
    }
    handleClose();
  };

  return (
    <>
      <IconButton size='small' onClick={handleClick}>
        <IconGengduo sx={{ fontSize: 16 }} />
      </IconButton>
      <Menu anchorEl={anchorEl} open={open} onClose={handleClose}>
        {record.status! !== 1 && (
          <MenuItem onClick={handleApprove}>通过</MenuItem>
        )}
        {record.status! !== -1 && (
          <MenuItem onClick={handleReject}>拒绝</MenuItem>
        )}
        <MenuItem onClick={handleDelete}>删除</MenuItem>
      </Menu>
    </>
  );
};

/** pic_urls: uploaded pictures, not in the generated type yet. */
type CommentListItem = DomainCommentListItem & { pic_urls?: string[] };

const Comments = ({ commentStatus }: { commentStatus: number }) => {
  const { kb_id = '' } = useAppSelector(state => state.config);
  const [data, setData] = useState<DomainCommentListItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [total, setTotal] = useState(0);
  const [selected, setSelected] = useState<string[]>([]);
  const baseUrl = useSiteUrl(kb_id);

  // implemented by this repository, not tied to the license edition
  const isEnableReview = isFeatureImplemented('commentAudit');

  const onDeleteComment = (id: string) => {
    Modal.confirm({
      title: '删除评论',
      content: '确定要删除该评论吗？',
      okText: '删除',
      okButtonProps: {
        color: 'error',
      },
      cancelButtonProps: {
        color: 'primary',
      },
      onOk: () => {
        postApiV1CommentDelete({ kb_id, ids: [id] }).then(() => {
          message.success('删除成功');
          refresh();
        });
      },
    });
  };

  const moderate = (ids: string[], status: 1 | -1) => {
    const action = status === 1 ? '通过' : '拒绝';
    Modal.confirm({
      title: `${action}评论`,
      content:
        (ids.length > 1
          ? `确定要${action}选中的 ${ids.length} 条评论吗？`
          : `确定要${action}该评论吗？`) +
        (status === 1 ? '通过后读者可以看到。' : '拒绝后读者看不到。'),
      okText: action,
      onOk: () => {
        postCommentModerate({ kb_id, ids, status })
          .then(() => message.success(`${action}成功`))
          .catch(() => {
            // refused (e.g. one was deleted meanwhile): the request client
            // has shown why, the list shows what is left
          })
          .finally(refresh);
      },
    });
  };

  const columns = [
    {
      dataIndex: 'node_name',
      title: '文档',
      width: 220,
      render: (text: string, record: DomainCommentListItem) => {
        return (
          <Ellipsis
            className='primary-color'
            sx={{ cursor: 'pointer' }}
            onClick={() => {
              if (record.node_id) {
                window.open(`${baseUrl}/node/${record.node_id}`, '_blank');
              }
            }}
          >
            {text || record.node_name || ''}
          </Ellipsis>
        );
      },
    },
    isEnableReview && {
      dataIndex: 'status',
      title: '状态',
      width: 100,
      render: (status: number) => {
        return <StatusTag status={status} />;
      },
    },
    {
      dataIndex: 'info',
      title: '姓名',
      width: 120,
      render: (text: DomainCommentListItem['info']) => {
        return <Box>{text?.user_name}</Box>;
      },
    },
    {
      dataIndex: 'content',
      title: '评论内容',
      render: (
        text: DomainCommentListItem['content'],
        record: CommentListItem,
      ) => {
        const pictures = (record.pic_urls || []).filter(url =>
          url.startsWith('/static-file/'),
        );
        return (
          <>
            {text}
            {pictures.length > 0 && (
              <Image.PreviewGroup>
                <Stack direction='row' flexWrap='wrap' gap={1} sx={{ mt: 1 }}>
                  {pictures.map(url => (
                    <Image
                      key={url}
                      alt='评论图片'
                      src={getBasePath(url)}
                      width={60}
                      height={60}
                      style={{
                        borderRadius: '4px',
                        objectFit: 'cover',
                        cursor: 'pointer',
                      }}
                      referrerPolicy='no-referrer'
                    />
                  ))}
                </Stack>
              </Image.PreviewGroup>
            )}
          </>
        );
      },
    },
    {
      dataIndex: 'ip_address',
      title: '来源 IP',
      width: 160,
      render: (ip_address: DomainCommentListItem['ip_address']) => {
        const {
          city = '',
          country = '',
          province = '',
          ip = '',
        } = ip_address || {};
        return (
          <>
            <Box>{ip}</Box>
            <Box sx={{ color: 'text.tertiary', fontSize: 12 }}>
              {country === '中国' ? `${province}-${city}` : `${country}`}
            </Box>
          </>
        );
      },
    },
    {
      dataIndex: 'created_at',
      title: '发布时间',
      width: 180,
      render: (text: string) => {
        return text ? dayjs(text).format('YYYY-MM-DD HH:mm:ss') : '';
      },
    },

    {
      dataIndex: 'opt',
      title: '操作',
      width: 80,
      render: (text: string, record: DomainCommentListItem) => {
        return isEnableReview ? (
          <ActionMenu
            record={record}
            onDeleteComment={onDeleteComment}
            onRejectComment={id => moderate([id], -1)}
            onApproveComment={id => moderate([id], 1)}
          />
        ) : (
          <ButtonBase
            disableRipple
            sx={{
              color: 'error.main',
            }}
            onClick={() => {
              onDeleteComment(record.id!);
            }}
          >
            删除
          </ButtonBase>
        );
      },
    },
  ].filter(Boolean);

  useEffect(() => {
    setPage(1);
  }, [commentStatus]);

  const getData = ({
    paramKbId,
    paramPage,
    paramPageSize,
    paramCommentStatus,
  }: {
    paramKbId?: string;
    paramPage?: number;
    paramPageSize?: number;
    paramCommentStatus?: number;
  }) => {
    setLoading(true);
    getApiV1Comment({
      kb_id: paramKbId || kb_id,
      page: paramPage || page,
      per_page: paramPageSize || pageSize,
      // @ts-expect-error 忽略类型错误
      status:
        (paramCommentStatus || commentStatus) === 99
          ? undefined
          : paramCommentStatus || commentStatus,
    })
      .then(res => {
        const current = paramPage || page;
        if (!res.data?.length && res.total && current > 1) {
          // the last comments of this page were deleted or left the filter
          setPage(1);
          getData({
            paramKbId,
            paramPage: 1,
            paramPageSize,
            paramCommentStatus,
          });
          return;
        }
        setData(res.data || []);
        setTotal(res.total || 0);
        setSelected([]);
      })
      .finally(() => {
        setLoading(false);
      });
  };

  const refresh = () => getData({});

  useEffect(() => {
    if (!kb_id) return;
    setPage(1);
    getData({
      paramPage: 1,
      paramKbId: kb_id,
      paramCommentStatus: commentStatus,
    });
  }, [kb_id, commentStatus]);

  const barHeight = selected.length ? SELECTION_BAR_HEIGHT : 0;

  return (
    <>
      {isEnableReview && (
        <SelectionBar count={selected.length} onClear={() => setSelected([])}>
          <Button size='small' onClick={() => moderate(selected, 1)}>
            批量通过
          </Button>
          <Button
            size='small'
            color='error'
            onClick={() => moderate(selected, -1)}
          >
            批量拒绝
          </Button>
        </SelectionBar>
      )}
      <Table
        // @ts-expect-error 忽略类型错误
        columns={columns}
        dataSource={data}
        rowKey='id'
        height={`calc(100vh - ${148 + barHeight}px)`}
        size='small'
        sx={{
          overflow: 'hidden',
          ...tableSx,
          '.MuiTableContainer-root': {
            height: `calc(100vh - ${148 + 70 + barHeight}px)`,
          },
        }}
        rowSelection={
          isEnableReview
            ? {
                selectedRowKeys: selected,
                onChange: keys => setSelected(keys as string[]),
              }
            : undefined
        }
        pagination={{
          total,
          page,
          pageSize,
          onChange: (page, pageSize) => {
            setPage(page);
            setPageSize(pageSize);
            getData({
              paramPage: page,
              paramPageSize: pageSize,
            });
          },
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
            <Stack alignItems={'center'} sx={{ mt: 20 }}>
              <img src={NoData} width={174} />
              <Box>暂无数据</Box>
            </Stack>
          )
        }
      />
    </>
  );
};

export default Comments;
