// "我的 MCP 密钥": personal tokens with which Claude Code, Codex and other
// MCP clients maintain the documents of one knowledge base as the member who
// created them. Reached from the personal area of the sidebar (members with
// document management cannot open the settings). A token is shown once,
// right after it was created.
import NoData from '@/assets/images/nodata.png';
import Card from '@/components/Card';
import { FormItem } from '@/components/Form';
import { getApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import {
  getKBMCPTokens,
  getMyMCPTokens,
  MCPTokenCreateResp,
  MCPTokenItem,
  postMCPToken,
  postRevokeKBMCPToken,
  postRevokeMyMCPToken,
} from '@/request/mcpToken';
import { ConstsUserRole } from '@/request/types';
import { useAppSelector } from '@/store';
import { copyText } from '@/utils';
import {
  checkMCPTokenName,
  grantableMCPPerms,
  mcpAuthHeader,
  MCP_TOKEN_DAYS,
  MCP_TOKEN_DEFAULT_DAYS,
  MCP_TOKEN_PERM_LABELS,
  MCP_TOKEN_STATUS_LABELS,
  MCPTokenPermission,
} from '@/utils/mcpToken';
import { message, Modal, Table } from '@ctzhian/ui';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import {
  Alert,
  Box,
  Button,
  Chip,
  MenuItem,
  Select,
  Stack,
  TextField,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useState } from 'react';

const statusColor = {
  active: 'success',
  expired: 'default',
  revoked: 'default',
} as const;

const formatTime = (t: string | null) =>
  t ? dayjs(t).format('YYYY-MM-DD HH:mm') : '-';

// tokenColumns: the columns shared by both tables
const tokenColumns = (
  onRevoke: (t: MCPTokenItem) => void,
  withCreator: boolean,
): ColumnType<MCPTokenItem>[] => [
  { title: '名称', dataIndex: 'name' },
  ...(withCreator
    ? [
        {
          title: '创建人',
          dataIndex: 'user_account',
          render: (_: string, r: MCPTokenItem) =>
            r.user_name
              ? `${r.user_name}（${r.user_account}）`
              : r.user_account || '-',
        },
      ]
    : [
        {
          title: '知识库',
          dataIndex: 'kb_name',
          render: (text: string) => text || '（已删除）',
        },
      ]),
  {
    title: '权限',
    dataIndex: 'permission',
    width: 90,
    render: (p: MCPTokenPermission) => MCP_TOKEN_PERM_LABELS[p] || p,
  },
  {
    title: '密钥',
    dataIndex: 'token_prefix',
    render: (p: string) => (
      <Box component='code' sx={{ fontSize: 12 }}>
        {p}…
      </Box>
    ),
  },
  {
    title: '状态',
    dataIndex: 'status',
    width: 100,
    render: (s: MCPTokenItem['status']) => (
      <Chip
        size='small'
        label={MCP_TOKEN_STATUS_LABELS[s] || s}
        color={statusColor[s] || 'default'}
        variant='outlined'
      />
    ),
  },
  {
    title: '到期时间',
    dataIndex: 'expires_at',
    render: (t: string) => formatTime(t),
  },
  {
    title: '最后使用',
    dataIndex: 'last_used_at',
    render: (t: string | null, r: MCPTokenItem) =>
      t ? `${formatTime(t)}（${r.last_used_ip || '-'}）` : '从未使用',
  },
  {
    title: '操作',
    dataIndex: 'id',
    width: 70,
    // revoked and expired tokens: nothing to do (an empty cell, not the id)
    render: (_: string, r: MCPTokenItem) =>
      r.status === 'active' ? (
        <Button
          size='small'
          color='error'
          sx={{ minWidth: 0, p: 0 }}
          onClick={() => onRevoke(r)}
        >
          吊销
        </Button>
      ) : (
        <Box component='span' sx={{ color: 'text.disabled' }}>
          -
        </Box>
      ),
  },
];

const emptyTable = (loading: boolean, text: string) =>
  loading ? (
    <Box />
  ) : (
    <Stack alignItems={'center'} sx={{ py: 4 }}>
      <img src={NoData} width={140} />
      <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>{text}</Box>
    </Stack>
  );

type CreateForm = {
  kb_id: string;
  name: string;
  permission: MCPTokenPermission | '';
  days: number;
};

const McpKeys = () => {
  const { kb_id, kbList, kbDetail, user } = useAppSelector(
    state => state.config,
  );
  const isAdmin = user.role === ConstsUserRole.UserRoleAdmin;
  // every member's tokens of the current knowledge base: its full-control
  // members and system administrators
  const managesKB = isAdmin || kbDetail?.perm === 'full_control';

  const [mine, setMine] = useState<MCPTokenItem[]>([]);
  const [ofKB, setOfKB] = useState<MCPTokenItem[]>([]);
  const [loading, setLoading] = useState(false);

  const [createOpen, setCreateOpen] = useState(false);
  const [form, setForm] = useState<CreateForm>({
    kb_id: '',
    name: '',
    permission: '',
    days: MCP_TOKEN_DEFAULT_DAYS,
  });
  // the permission on the chosen knowledge base (undefined while loading)
  const [formKBPerm, setFormKBPerm] = useState<string | undefined>();
  const [submitting, setSubmitting] = useState(false);
  const [created, setCreated] = useState<MCPTokenCreateResp | null>(null);

  const loadMine = () => {
    setLoading(true);
    getMyMCPTokens()
      .then(res => setMine(res || []))
      .finally(() => setLoading(false));
  };
  const loadKB = () => {
    if (!managesKB || !kb_id) {
      setOfKB([]);
      return;
    }
    getKBMCPTokens({ kb_id }).then(res => setOfKB(res || []));
  };
  const reload = () => {
    loadMine();
    loadKB();
  };

  useEffect(loadMine, []);
  useEffect(loadKB, [kb_id, managesKB]);

  const chooseKB = (id: string) => {
    setForm(f => ({ ...f, kb_id: id, permission: '' }));
    setFormKBPerm(undefined);
    if (!id) return;
    getApiV1KnowledgeBaseDetail({ id }).then(res => {
      const perm = res?.perm;
      setFormKBPerm(perm || '');
      const perms = grantableMCPPerms(perm, isAdmin);
      setForm(f => (f.kb_id === id ? { ...f, permission: perms[0] || '' } : f));
    });
  };

  const openCreate = () => {
    setForm({
      kb_id: '',
      name: '',
      permission: '',
      days: MCP_TOKEN_DEFAULT_DAYS,
    });
    setFormKBPerm(undefined);
    setCreateOpen(true);
    if (kb_id) chooseKB(kb_id);
  };

  const perms =
    formKBPerm === undefined ? [] : grantableMCPPerms(formKBPerm, isAdmin);

  const submit = () => {
    if (!form.kb_id) {
      message.error('请选择知识库');
      return;
    }
    const name = checkMCPTokenName(form.name);
    if (!name.ok) {
      message.error(name.error);
      return;
    }
    if (!form.permission) {
      message.error('你在该知识库没有文档管理或完全控制权限，不能创建密钥');
      return;
    }
    setSubmitting(true);
    postMCPToken({
      kb_id: form.kb_id,
      name: name.name,
      permission: form.permission,
      expires_in_days: form.days,
    })
      .then(res => {
        setCreateOpen(false);
        setCreated(res);
        reload();
      })
      .finally(() => setSubmitting(false));
  };

  const revoke = (t: MCPTokenItem, inKB: boolean) => {
    Modal.confirm({
      title: '吊销密钥',
      content: `吊销后「${t.name}」立即失效，使用它的工具需要换新的密钥。确定吊销吗？`,
      okText: '吊销',
      onOk: () =>
        (inKB
          ? postRevokeKBMCPToken({ kb_id: t.kb_id, id: t.id })
          : postRevokeMyMCPToken({ id: t.id })
        ).then(() => {
          message.success('已吊销');
          reload();
        }),
    });
  };

  const kbName = kbList?.find(it => it.id === kb_id)?.name || '';

  return (
    <Stack gap={2} sx={{ pb: 2 }}>
      <Card>
        <Stack
          direction={'row'}
          alignItems={'center'}
          justifyContent={'space-between'}
          gap={2}
          sx={{ p: 2, pl: 3 }}
        >
          <Box>
            <Box sx={{ fontWeight: 'bold' }}>我的 MCP 密钥</Box>
            <Box sx={{ fontSize: 12, color: 'text.tertiary', mt: 0.5 }}>
              让 Claude Code、Codex
              等工具以你的身份维护一个知识库的文档。密钥只对一个知识库有效，权限不超过你在该库的当前权限。被移出知识库或离职后，你的密钥自动吊销；降权后，超出新权限的密钥自动吊销（降为数据运营时全部吊销），恢复权限后也不会再生效。
            </Box>
          </Box>
          <Button
            variant='contained'
            size='small'
            onClick={openCreate}
            sx={{ flexShrink: 0, whiteSpace: 'nowrap' }}
          >
            创建密钥
          </Button>
        </Stack>
        <Table
          columns={tokenColumns(t => revoke(t, false), false)}
          dataSource={mine}
          rowKey='id'
          size='small'
          pagination={false}
          updateScrollTop={false}
          renderEmpty={emptyTable(loading, '还没有密钥')}
        />
      </Card>

      {managesKB && kb_id && (
        <Card>
          <Box sx={{ p: 2, pl: 3 }}>
            <Box sx={{ fontWeight: 'bold' }}>
              本知识库的全部密钥{kbName ? `（${kbName}）` : ''}
            </Box>
            <Box sx={{ fontSize: 12, color: 'text.tertiary', mt: 0.5 }}>
              你可以查看并吊销本知识库所有成员的密钥，但看不到密钥本身。
            </Box>
          </Box>
          <Table
            columns={tokenColumns(t => revoke(t, true), true)}
            dataSource={ofKB}
            rowKey='id'
            size='small'
            pagination={false}
            updateScrollTop={false}
            renderEmpty={emptyTable(false, '本知识库还没有密钥')}
          />
        </Card>
      )}

      <Modal
        title='创建 MCP 密钥'
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={submit}
        okText='创建'
        okButtonProps={{ loading: submitting }}
        width={520}
      >
        <Stack gap={2}>
          <FormItem label='知识库' required>
            <Select
              fullWidth
              size='small'
              value={form.kb_id}
              onChange={e => chooseKB(e.target.value)}
            >
              {(kbList || []).map(kb => (
                <MenuItem key={kb.id} value={kb.id}>
                  {kb.name}
                </MenuItem>
              ))}
            </Select>
          </FormItem>
          <FormItem label='名称' required>
            <TextField
              fullWidth
              size='small'
              value={form.name}
              placeholder='例如：Claude Code 笔记本'
              inputProps={{ maxLength: 64 }}
              onChange={e => setForm(f => ({ ...f, name: e.target.value }))}
            />
          </FormItem>
          <FormItem label='权限' required>
            <Select
              fullWidth
              size='small'
              value={form.permission}
              disabled={perms.length === 0}
              onChange={e =>
                setForm(f => ({
                  ...f,
                  permission: e.target.value as MCPTokenPermission,
                }))
              }
            >
              {perms.map(p => (
                <MenuItem key={p} value={p}>
                  {MCP_TOKEN_PERM_LABELS[p]}
                </MenuItem>
              ))}
            </Select>
            {form.kb_id && formKBPerm !== undefined && perms.length === 0 && (
              <Box sx={{ fontSize: 12, color: 'error.main', mt: 1 }}>
                你在该知识库没有文档管理或完全控制权限，不能创建密钥。
              </Box>
            )}
          </FormItem>
          <FormItem label='有效期' required>
            <Select
              fullWidth
              size='small'
              value={form.days}
              onChange={e =>
                setForm(f => ({ ...f, days: Number(e.target.value) }))
              }
            >
              {MCP_TOKEN_DAYS.map(d => (
                <MenuItem key={d} value={d}>
                  {d} 天
                </MenuItem>
              ))}
            </Select>
          </FormItem>
        </Stack>
      </Modal>

      <Modal
        title='密钥已创建'
        open={!!created}
        onCancel={() => setCreated(null)}
        onOk={() => setCreated(null)}
        okText='我已保存'
        showCancel={false}
        width={600}
      >
        {created && (
          <Stack gap={2}>
            <Alert severity='warning'>
              密钥只显示这一次，关闭后无法再查看。请现在复制并保存到 MCP
              客户端的配置里。
            </Alert>
            <Stack direction={'row'} gap={1} alignItems={'center'}>
              <TextField
                fullWidth
                size='small'
                value={created.token}
                InputProps={{ readOnly: true, sx: { fontFamily: 'monospace' } }}
                onFocus={e => e.target.select()}
              />
              <Button
                variant='contained'
                size='small'
                sx={{ flexShrink: 0 }}
                onClick={() => copyText(created.token)}
              >
                复制
              </Button>
            </Stack>
            <Box
              sx={{ fontSize: 12, color: 'text.secondary', lineHeight: '20px' }}
            >
              知识库：{created.kb_name}；权限：
              {MCP_TOKEN_PERM_LABELS[created.permission]}；到期：
              {formatTime(created.expires_at)}。
              <br />在 MCP 客户端里作为请求头使用：
              <Box component='code' sx={{ wordBreak: 'break-all' }}>
                {mcpAuthHeader(created.token_prefix + '…')}
              </Box>
            </Box>
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};

export default McpKeys;
