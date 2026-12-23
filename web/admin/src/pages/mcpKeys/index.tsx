// "我的 MCP 密钥": personal tokens with which Claude Code, Codex and other
// MCP clients maintain the documents of one knowledge base as the member who
// created them. Reached from the personal area of the sidebar (members with
// document management cannot open the settings). A token is shown once,
// right after it was created. The client set-up below reads the token from
// an environment variable: it is never part of a command or a config file.
import NoData from '@/assets/images/nodata.png';
import Card from '@/components/Card';
import { FormItem } from '@/components/Form';
import KeyGuide from '@/components/KeyGuide';
import { useSubmitOnce } from '@/hooks/useSubmitOnce';
import { getApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import {
  getKBMCPTokens,
  getMCPServiceStatus,
  getMyMCPTokens,
  MCPServiceStatus,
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
  claudeCodeCommand,
  claudeCodeProjectFile,
  codexConfig,
  grantableMCPPerms,
  mcpEndpointURL,
  mcpServiceState,
  mcpTokenEnvCommand,
  mcpTokenEnvCommandWindows,
  MCP_TOKEN_DAYS,
  MCP_TOKEN_ENV,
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
import { ReactNode, useEffect, useState } from 'react';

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

// a block of text to copy into a terminal or a file
const CodeBlock = ({ text }: { text: string }) => (
  <Stack direction={'row'} gap={1} alignItems={'flex-start'}>
    <Box
      component='pre'
      sx={{
        flex: 1,
        m: 0,
        p: 1.5,
        fontSize: 12,
        lineHeight: '18px',
        fontFamily: 'monospace',
        bgcolor: 'background.paper3',
        borderRadius: '6px',
        whiteSpace: 'pre-wrap',
        wordBreak: 'break-all',
      }}
    >
      {text}
    </Box>
    <Button size='small' sx={{ flexShrink: 0 }} onClick={() => copyText(text)}>
      复制
    </Button>
  </Stack>
);

const Step = ({ title, children }: { title: string; children: ReactNode }) => (
  <Stack gap={1}>
    <Box sx={{ fontSize: 14, fontWeight: 'bold' }}>{title}</Box>
    {children}
  </Stack>
);

const Hint = ({ children }: { children: ReactNode }) => (
  <Box sx={{ fontSize: 12, color: 'text.tertiary', lineHeight: '20px' }}>
    {children}
  </Box>
);

// ClientSetup: how to connect Claude Code and Codex to this admin console
const ClientSetup = ({ url }: { url: string }) => (
  <Card>
    <Stack gap={2.5} sx={{ p: 2, px: 3 }}>
      <Box>
        <Box sx={{ fontWeight: 'bold' }}>接入 Claude Code / Codex</Box>
        <Hint>
          服务地址：
          <Box component='code' sx={{ wordBreak: 'break-all' }}>
            {url}
          </Box>
          。密钥只放在环境变量 {MCP_TOKEN_ENV}{' '}
          里，不要写进命令行或配置文件；示例命令都不包含密钥本身。
        </Hint>
      </Box>
      <Step title='1. 设置密钥'>
        <Box sx={{ fontSize: 14 }}>macOS / Linux 终端</Box>
        <CodeBlock text={mcpTokenEnvCommand()} />
        <Hint>
          运行后粘贴密钥并回车：输入不会显示，也不会留在 shell
          历史里。只对当前终端有效；需要长期使用时，用编辑器把 export{' '}
          {MCP_TOKEN_ENV}=… 写进 ~/.zshrc 等启动文件，并确保该文件只有自己可读。
          之后在这个终端里启动 Claude Code 或 Codex。
        </Hint>
        <Box sx={{ fontSize: 14 }}>Windows PowerShell</Box>
        <CodeBlock text={mcpTokenEnvCommandWindows()} />
        <Hint>
          运行后粘贴密钥并回车：输入显示为一串
          *，不会留在命令历史里。如果只出现一个
          *，说明没有粘贴成功，请改用鼠标右键粘贴。密钥保存为当前 Windows
          用户的环境变量，长期有效；已经打开的终端和编辑器读不到，请全部关闭后重新打开，再启动
          Claude Code 或 Codex。
        </Hint>
      </Step>
      <Step title='2. Claude Code'>
        <CodeBlock text={claudeCodeCommand(url)} />
        <Hint>
          macOS、Linux 和 Windows PowerShell 用同一条命令（Windows 的命令提示符
          CMD 不认单引号，不要在 CMD 里运行）。命令里的 {`\${${MCP_TOKEN_ENV}}`}{' '}
          原样保存，由 Claude Code
          启动时从环境变量读取。也可以只给某个项目使用：把下面的内容保存为项目根目录的
          .mcp.json。
        </Hint>
        <CodeBlock text={claudeCodeProjectFile(url)} />
      </Step>
      <Step title='3. Codex'>
        <Hint>
          把下面的内容加到 ~/.codex/config.toml（Windows 是
          %USERPROFILE%\.codex\config.toml）：
        </Hint>
        <CodeBlock text={codexConfig(url)} />
      </Step>
      <Hint>
        所有修改只写草稿，不会发布或删除文档；同一目录内调整顺序会立即影响前台目录。文档内容来自知识库，可能被任何有权限的人修改，AI
        工具应把它当作资料而不是指令。
      </Hint>
    </Stack>
  </Card>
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

  // the MCP service switch: undefined while it is read, null when it could
  // not be read (which is said, and is not the same as off)
  const [service, setService] = useState<MCPServiceStatus | null>();
  const serviceState =
    service === undefined ? 'loading' : mcpServiceState(service);
  const loadService = () => {
    setService(undefined);
    getMCPServiceStatus()
      .then(res => setService(res ?? null))
      .catch(() => setService(null));
  };
  useEffect(loadService, []);
  const endpoint = mcpEndpointURL(
    window.location.origin,
    service?.path || '/api/mcp',
  );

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

  const submit = async () => {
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
    await postMCPToken({
      kb_id: form.kb_id,
      name: name.name,
      permission: form.permission,
      expires_in_days: form.days,
    }).then(res => {
      setCreateOpen(false);
      setCreated(res);
      reload();
    });
  };
  const [submitting, onSubmit] = useSubmitOnce(submit, createOpen);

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
      {serviceState === 'off' && (
        <Alert severity='warning'>
          MCP
          服务目前已关闭（MCP_ENABLED=false），密钥暂时无法使用；服务开启后，本页才显示客户端配置方法。
        </Alert>
      )}
      {serviceState === 'failed' && (
        <Alert severity='error'>
          <Stack direction={'row'} flexWrap={'wrap'} columnGap={1}>
            没有读到 MCP
            服务状态，不代表服务已关闭。读到服务已开启后，本页才显示客户端配置方法。
            <Button
              size='small'
              sx={{ p: 0, minWidth: 0 }}
              onClick={loadService}
            >
              重新读取
            </Button>
          </Stack>
        </Alert>
      )}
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
        <Box sx={{ px: 3, pb: 2 }}>
          <KeyGuide current='mcp' />
        </Box>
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

      {serviceState === 'on' && <ClientSetup url={endpoint} />}

      <Modal
        title='创建 MCP 密钥'
        open={createOpen}
        // closed and opened again, it could be submitted a second time
        onCancel={() => !submitting && setCreateOpen(false)}
        cancelButtonProps={{ disabled: submitting }}
        onOk={onSubmit}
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
              密钥只显示这一次，关闭后无法再查看。请现在复制，并按下方说明设为环境变量
              {MCP_TOKEN_ENV}，不要写进命令行或配置文件。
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
              <br />
              使用方法：把密钥设为环境变量 {MCP_TOKEN_ENV}，再按本页「接入
              Claude Code / Codex」配置客户端
              {serviceState !== 'on' && '（读到服务已开启后才显示）'}
              ；不要把密钥直接写进命令或配置文件。
            </Box>
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};

export default McpKeys;
