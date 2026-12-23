import Card from '@/components/Card';
import { tableSx } from '@/constant/styles';
import { Ellipsis, Table } from '@ctzhian/ui';
import type { ColumnType } from '@ctzhian/ui/dist/Table';
import { Box, Chip, MenuItem, Stack, TextField } from '@mui/material';
import { styled } from '@mui/material/styles';
import dayjs from 'dayjs';
import { useEffect, useState } from 'react';
import VersionMask from '@/components/VersionMask';
import {
  isFeatureImplemented,
  PROFESSION_VERSION_PERMISSION,
} from '@/constant/version';

import { useURLSearchParams } from '@/hooks';
import {
  getContributeList,
  type ContributeItem,
  type ContributeStatus,
} from '@/request/contribute';
import { useAppSelector } from '@/store';
import { contributeTitle, submitterName } from '@/utils/contribute';
import ContributePreviewModal from './ContributePreviewModal';

const StyledSearchRow = styled(Stack)(({ theme }) => ({
  padding: theme.spacing(2),
  gap: theme.spacing(2),
  backgroundColor: theme.palette.background.paper,
  borderRadius: theme.shape.borderRadius,
}));

const statusColorMap: Record<
  ContributeStatus,
  { label: string; color: 'success' | 'error' | 'warning' }
> = {
  pending: { label: '等待处理', color: 'warning' },
  approved: { label: '已采纳', color: 'success' },
  rejected: { label: '已拒绝', color: 'error' },
};

export default function ContributionPage() {
  const { kb_id = '', license } = useAppSelector(state => state.config);
  const enabled =
    isFeatureImplemented('contribute') ||
    PROFESSION_VERSION_PERMISSION.includes(license.edition!);
  const [searchParams, setSearchParams] = useURLSearchParams();
  const page = Number(searchParams.get('page') || '1');
  const pageSize = Number(searchParams.get('page_size') || '20');
  const nodeNameParam = searchParams.get('node_name') || '';
  const authNameParam = searchParams.get('auth_name') || '';
  const statusParam = searchParams.get('status') || '';
  const [searchDoc, setSearchDoc] = useState(nodeNameParam);
  const [searchUser, setSearchUser] = useState(authNameParam);
  const [data, setData] = useState<ContributeItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [total, setTotal] = useState(0);

  const [previewRow, setPreviewRow] = useState<ContributeItem | null>(null);
  const [open, setOpen] = useState(false);

  const openDialog = (row: ContributeItem) => {
    setPreviewRow(row);
    setOpen(true);
  };

  const columns: ColumnType<ContributeItem>[] = [
    {
      dataIndex: 'contribute_name',
      title: '文档',
      width: 280,
      render: (_: string, record) => {
        return (
          <Stack direction='row' alignItems='center' gap={1}>
            <Box
              sx={{
                transform: 'scale(0.85)',
                fontSize: 12,
                color: 'light.main',
                p: '2px 4px',
                borderRadius: 1,
                flexShrink: 0,
                lineHeight: 1,
                bgcolor: record.type !== 'add' ? 'error.main' : 'info.main',
              }}
            >
              {record.type === 'add' ? '新增' : '编辑'}
            </Box>

            <Ellipsis
              className='primary-color'
              sx={{ cursor: 'pointer' }}
              onClick={() => openDialog(record)}
            >
              {contributeTitle(record)}
            </Ellipsis>
            {record.node_deleted && (
              <Box sx={{ flexShrink: 0, fontSize: 12, color: 'text.tertiary' }}>
                文档已删除
              </Box>
            )}
          </Stack>
        );
      },
    },
    {
      dataIndex: 'reason',
      title: '更新说明',
      render: (text: string) => {
        return <>{text || '-'}</>;
      },
    },
    {
      dataIndex: 'auth_name',
      title: '用户',
      width: 160,
      render: (_: string, record) => {
        return <>{submitterName(record)}</>;
      },
    },
    {
      dataIndex: 'created_at',
      title: '时间',
      width: 180,
      render: (text: string) => {
        return (
          <Stack>
            <Box>{dayjs(text).fromNow()}</Box>
            <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
              {dayjs(text).format('YYYY-MM-DD HH:mm:ss')}
            </Box>
          </Stack>
        );
      },
    },
    {
      dataIndex: 'status',
      title: '操作选项',
      width: 120,
      render: (_, record) => {
        const s = statusColorMap[record.status];
        return record.status !== 'pending' ? (
          <Chip
            label={s.label}
            color={s.color}
            variant='outlined'
            size='small'
            onClick={() => openDialog(record)}
            sx={{ cursor: 'pointer' }}
          />
        ) : (
          <Box
            sx={{ color: 'info.main', cursor: 'pointer' }}
            onClick={() => openDialog(record)}
          >
            {s.label}
          </Box>
        );
      },
    },
  ];

  const getData = () => {
    setLoading(true);
    getContributeList({
      page,
      per_page: pageSize,
      kb_id,
      status: statusParam,
      node_name: nodeNameParam,
      auth_name: authNameParam,
    })
      .then(res => {
        setData(res.list || []);
        setTotal(res.total || 0);
      })
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    if (kb_id && enabled) getData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    page,
    pageSize,
    nodeNameParam,
    authNameParam,
    statusParam,
    kb_id,
    enabled,
  ]);

  return (
    <Card>
      <VersionMask
        permission={enabled ? undefined : PROFESSION_VERSION_PERMISSION}
      >
        <Stack
          direction='row'
          alignItems={'center'}
          justifyContent={'space-between'}
          sx={{ p: 2 }}
        >
          <StyledSearchRow direction='row' sx={{ p: 0, flex: 1 }}>
            <TextField
              fullWidth
              size='small'
              label='文档'
              value={searchDoc}
              onKeyUp={e => {
                if (e.key === 'Enter') {
                  setSearchParams({ node_name: searchDoc || '', page: '1' });
                }
              }}
              onBlur={e => {
                setSearchParams({ node_name: e.target.value, page: '1' });
              }}
              onChange={e => setSearchDoc(e.target.value)}
              sx={{ width: 200 }}
            />
            <TextField
              fullWidth
              size='small'
              label='用户'
              value={searchUser}
              onKeyUp={e => {
                if (e.key === 'Enter') {
                  setSearchParams({ auth_name: searchUser || '', page: '1' });
                }
              }}
              onBlur={e => {
                setSearchParams({ auth_name: e.target.value, page: '1' });
              }}
              onChange={e => setSearchUser(e.target.value)}
              sx={{ width: 200 }}
            />
            <TextField
              select
              size='small'
              label='状态'
              value={statusParam}
              onChange={e =>
                setSearchParams({ status: e.target.value, page: '1' })
              }
              slotProps={{
                select: { displayEmpty: true },
                inputLabel: { shrink: true },
              }}
              sx={{ width: 140 }}
            >
              <MenuItem value=''>全部</MenuItem>
              {Object.entries(statusColorMap).map(([value, { label }]) => (
                <MenuItem key={value} value={value}>
                  {label}
                </MenuItem>
              ))}
            </TextField>
          </StyledSearchRow>
        </Stack>
        <Table
          columns={columns}
          dataSource={data}
          rowKey='id'
          height='calc(100vh - 148px)'
          size='small'
          sx={{
            overflow: 'hidden',
            ...tableSx,
            '.MuiTableContainer-root': {
              height: 'calc(100vh - 148px - 70px)',
            },
          }}
          pagination={{
            total,
            page,
            pageSize,
            onChange: (page, pageSize) => {
              setSearchParams({
                page: String(page),
                page_size: String(pageSize),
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
        />

        <ContributePreviewModal
          open={open}
          row={previewRow}
          onClose={() => setOpen(false)}
          onHandled={getData}
        />
      </VersionMask>
    </Card>
  );
}
