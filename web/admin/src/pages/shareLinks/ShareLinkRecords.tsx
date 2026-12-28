// The records of share links: the visits of one link (when, which document,
// from where, which browser; wrong passwords too) and what was done to the
// links of a knowledge base, also to the ones deleted since (who, when, what;
// never the token or the password). The source addresses are only sent to
// full control and system administrators. Visits are kept for 90 days.
import { tableSx } from '@/constant/styles';
import {
  getShareLinkAudits,
  getShareLinkVisits,
  ShareLinkAudit,
  ShareLinkItem,
  ShareLinkVisit,
} from '@/request/shareLinks';
import {
  describeChange,
  formatShareTime,
  SHARE_LINK_ACTIONS,
} from '@/utils/shareLinks';
import { CusTabs, Ellipsis, Modal, Table } from '@ctzhian/ui';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import { Box, Stack } from '@mui/material';
import { useEffect, useState } from 'react';

const PER_PAGE = 10;

// visits have no id of their own in the response
type VisitRow = ShareLinkVisit & { key: string };

type Props = {
  open: boolean;
  onClose: () => void;
  kbId: string;
  /** one link; without it the records of the whole knowledge base */
  link?: ShareLinkItem | null;
};

const ShareLinkRecords = ({ open, onClose, kbId, link }: Props) => {
  const [tab, setTab] = useState<'visits' | 'audits'>('visits');
  const [page, setPage] = useState(1);
  const [visits, setVisits] = useState<VisitRow[]>([]);
  const [audits, setAudits] = useState<ShareLinkAudit[]>([]);
  const [total, setTotal] = useState(0);
  const [ipVisible, setIPVisible] = useState(false);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!open) return;
    setTab(link ? 'visits' : 'audits');
    setPage(1);
  }, [open, link]);

  useEffect(() => {
    if (!open || !kbId) return;
    let current = true;
    setLoading(true);
    const done = () => current && setLoading(false);
    if (tab === 'visits' && link) {
      getShareLinkVisits({
        kb_id: kbId,
        id: link.id,
        page,
        per_page: PER_PAGE,
      })
        .then(res => {
          if (!current) return;
          setVisits(
            (res.data || []).map((it, i) => ({ ...it, key: `${page}-${i}` })),
          );
          setTotal(res.total);
          setIPVisible(res.ip_visible);
        })
        .finally(done);
    } else {
      getShareLinkAudits({
        kb_id: kbId,
        ...(link && { link_id: link.id }),
        page,
        per_page: PER_PAGE,
      })
        .then(res => {
          if (!current) return;
          setAudits(res.data || []);
          setTotal(res.total);
        })
        .finally(done);
    }
    return () => {
      current = false;
    };
  }, [open, kbId, link, tab, page]);

  const visitColumns: ColumnType<VisitRow>[] = [
    {
      title: '时间',
      dataIndex: 'created_at',
      width: 150,
      render: (t: string) => formatShareTime(t),
    },
    {
      title: '事件',
      dataIndex: 'kind',
      width: 90,
      render: (k: ShareLinkVisit['kind']) =>
        k === 'wrong_password' ? (
          <Box component='span' sx={{ color: 'warning.main' }}>
            密码错误
          </Box>
        ) : (
          '打开'
        ),
    },
    {
      title: '打开的文档',
      dataIndex: 'node_name',
      render: (n: string, r: ShareLinkVisit) => (
        <Ellipsis>{n || (r.node_id ? '（已删除）' : '-')}</Ellipsis>
      ),
    },
    ...(ipVisible
      ? [
          {
            title: '来源 IP',
            dataIndex: 'ip',
            width: 140,
            render: (ip: string) => ip || '-',
          },
        ]
      : []),
    {
      title: '浏览器',
      dataIndex: 'browser',
      width: 130,
      render: (b: string, r: ShareLinkVisit) => (
        <Box title={r.user_agent}>{b || '-'}</Box>
      ),
    },
  ];

  const auditColumns: ColumnType<ShareLinkAudit>[] = [
    {
      title: '时间',
      dataIndex: 'created_at',
      width: 150,
      render: (t: string) => formatShareTime(t),
    },
    {
      title: '操作人',
      dataIndex: 'actor_name',
      width: 110,
      render: (n: string) => <Ellipsis>{n || '-'}</Ellipsis>,
    },
    {
      title: '操作',
      dataIndex: 'action',
      width: 70,
      render: (a: ShareLinkAudit['action']) => SHARE_LINK_ACTIONS[a] || a,
    },
    {
      title: '分享',
      dataIndex: 'node_name',
      render: (n: string, r: ShareLinkAudit) =>
        r.action === 'switch' ? (
          '知识库'
        ) : (
          <Ellipsis>
            {n || '-'}
            {r.token_prefix && (
              <Box
                component='span'
                sx={{ color: 'text.tertiary', fontFamily: 'monospace', ml: 1 }}
              >
                {r.token_prefix}…
              </Box>
            )}
          </Ellipsis>
        ),
    },
    {
      title: '内容',
      dataIndex: 'change',
      render: (_: unknown, r: ShareLinkAudit) => (
        <Ellipsis>{describeChange(r) || '-'}</Ellipsis>
      ),
    },
  ];

  const pagination = {
    total,
    page,
    pageSize: PER_PAGE,
    onChange: (p: number) => setPage(p),
  };
  const empty = (
    <Stack alignItems={'center'} sx={{ py: 4, color: 'text.tertiary' }}>
      {loading ? '读取中' : '暂无记录'}
    </Stack>
  );

  return (
    <Modal
      title={link ? `「${link.node_name}」的记录` : '分享操作记录'}
      open={open}
      onCancel={onClose}
      footer={null}
      width={860}
    >
      <Stack gap={1.5}>
        {link && (
          <CusTabs
            value={tab}
            size='small'
            onChange={v => {
              setTab(v as 'visits' | 'audits');
              setPage(1);
            }}
            list={[
              { label: '访问记录', value: 'visits' },
              { label: '操作记录', value: 'audits' },
            ]}
          />
        )}
        <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
          {tab === 'visits'
            ? `访问记录保留 90 天。共打开 ${link?.visit_count ?? 0} 次，密码输错 ${link?.password_failures ?? 0} 次。${ipVisible ? '' : '来源 IP 只有完全控制权限和系统管理员能看到。'}`
            : '删除的分享链接也保留操作记录；不记录密码和完整链接。'}
        </Box>
        {tab === 'visits' && link ? (
          <Table
            columns={visitColumns}
            dataSource={visits}
            rowKey='key'
            size='small'
            sx={tableSx}
            pagination={pagination}
            renderEmpty={empty}
          />
        ) : (
          <Table
            columns={auditColumns}
            dataSource={audits}
            rowKey='id'
            size='small'
            sx={tableSx}
            pagination={pagination}
            renderEmpty={empty}
          />
        )}
      </Stack>
    </Modal>
  );
};

export default ShareLinkRecords;
