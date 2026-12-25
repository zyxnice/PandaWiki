// "给读者：查阅已发布文档" below the maintainers' card of "MCP 设置": whether
// the readers of this knowledge base may use the read-only MCP service, its
// address, and the keys they made. The keys themselves cannot be shown: the
// server only has the first characters.
import ShowText from '@/components/ShowText';
import { getFileAccess } from '@/request/fileAccess';
import { getApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import {
  getMCPReaderKeys,
  getMCPReaderSetting,
  MCPReaderKey,
  MCPReaderKeys,
  MCPReaderSetting,
  postRevokeAllMCPReaderKeys,
  postRevokeMCPReaderKey,
  putMCPReaderSetting,
} from '@/request/mcpReader';
import { DomainAccessSettings } from '@/request/types';
import { useAppSelector } from '@/store';
import {
  READER_KEY_STATUS,
  readerKeyStatus,
  readerMcpAddress,
  readerMcpProblem,
} from '@/utils/mcpReader';
import { message, Modal, Table } from '@ctzhian/ui';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import { Box, Button, Chip, Stack, Switch, Tooltip } from '@mui/material';
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn';
import relativeTime from 'dayjs/plugin/relativeTime';
import { ReactNode, useCallback, useEffect, useState } from 'react';
import { FormItem, SettingCardItem } from './Common';

dayjs.extend(relativeTime);

const formatDate = (t: string) => dayjs(t).format('YYYY-MM-DD');

const wrap = (text: string) => (
  <Box sx={{ overflowWrap: 'anywhere' }}>{text}</Box>
);

const readerOf = (key: MCPReaderKey) => key.reader_name || key.wecom_userid;

// widths without the padding of the cells; the name gets what is left
const columns = (
  onRevoke: (key: MCPReaderKey) => void,
): ColumnType<MCPReaderKey>[] => [
  {
    title: '读者',
    dataIndex: 'reader_name',
    width: 90,
    render: (_: string, key) => wrap(readerOf(key)),
  },
  { title: '密钥名称', dataIndex: 'name', render: wrap },
  {
    title: '密钥开头',
    dataIndex: 'token_prefix',
    width: 140,
    render: (prefix: string) => <code>{prefix}…</code>,
  },
  {
    title: '创建时间',
    dataIndex: 'created_at',
    width: 90,
    render: formatDate,
  },
  {
    title: '最后使用',
    dataIndex: 'last_used_at',
    width: 80,
    render: (t: string | null) =>
      t ? dayjs(t).locale('zh-cn').fromNow() : '从未使用',
  },
  {
    title: '到期时间',
    dataIndex: 'expires_at',
    width: 90,
    render: formatDate,
  },
  {
    title: '状态',
    dataIndex: 'status',
    width: 62,
    render: (_: string, key) => {
      const status = readerKeyStatus(key);
      return (
        <Tooltip
          arrow
          title={
            status === 'inactive' &&
            '上次检查时这位成员已离职、停用或不在允许范围内'
          }
        >
          <Chip
            size='small'
            variant='outlined'
            label={READER_KEY_STATUS[status]}
            color={
              status === 'active'
                ? 'success'
                : status === 'inactive'
                  ? 'warning'
                  : 'default'
            }
          />
        </Tooltip>
      );
    },
  },
  {
    title: '操作',
    dataIndex: 'id',
    width: 30,
    render: (_: string, key) =>
      key.status === 'active' ? (
        <Button
          size='small'
          color='error'
          sx={{ minWidth: 0, p: 0 }}
          onClick={() => onRevoke(key)}
        >
          吊销
        </Button>
      ) : (
        '-'
      ),
  },
];

const Row = ({ children }: { children: ReactNode }) => (
  <Stack
    direction='row'
    alignItems='center'
    flexWrap='wrap'
    gap={1}
    sx={{ flex: 1, minWidth: 0, fontSize: 14 }}
  >
    {children}
  </Stack>
);

type Loaded = { setting: MCPReaderSetting; access: DomainAccessSettings };

/** one knowledge base: give it the id as its key */
const CardReaderMCP = () => {
  const { kb_id } = useAppSelector(state => state.config);
  // undefined while they are read, null when they could not be read
  const [loaded, setLoaded] = useState<Loaded | null>();
  const [keys, setKeys] = useState<MCPReaderKeys | null>();
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [asking, setAsking] = useState(false);

  const load = useCallback(
    () =>
      Promise.all([
        getMCPReaderSetting({ kb_id }),
        getApiV1KnowledgeBaseDetail({ id: kb_id }),
      ]).then(
        ([setting, kb]) =>
          setLoaded(setting && { setting, access: kb?.access_settings ?? {} }),
        () => setLoaded(null),
      ),
    [kb_id],
  );
  const loadKeys = useCallback(
    () =>
      getMCPReaderKeys({ kb_id, page, per_page: pageSize }).then(
        res => setKeys(res ?? null),
        () => setKeys(null),
      ),
    [kb_id, page, pageSize],
  );
  useEffect(() => {
    load();
  }, [load]);
  useEffect(() => {
    loadKeys();
  }, [loadKeys]);

  const switchTo = (enabled: boolean) =>
    putMCPReaderSetting({ kb_id, enabled })
      .then(() => {
        message.success(enabled ? '已开启' : '已关闭');
      })
      // also after an error: it may have been changed nevertheless
      .finally(load);

  const askToAllow = async () => {
    setAsking(true);
    const files = await getFileAccess({ kb_id, brief: true }).catch(() => null);
    setAsking(false);
    Modal.confirm({
      title: '允许读者用 AI 工具查阅？',
      content: (
        <>
          能登录这个知识库的人都可以领取密钥。文档内容会发送到他们使用的 AI
          工具。
          {files?.mode !== 'enforce' && (
            <Box sx={{ mt: 1, color: 'warning.main' }}>
              {files
                ? '当前附件访问控制不是「强制」，拿到附件链接的人不登录也能打开。'
                : '没有读到附件访问控制的设置。如果不是「强制」，拿到附件链接的人不登录也能打开。'}
            </Box>
          )}
        </>
      ),
      cancelText: '取消',
      okText: '允许',
      onOk: () => switchTo(true),
    });
  };

  const askToClose = () =>
    Modal.confirm({
      title: '关闭读者的使用？',
      content:
        '关闭后所有读者密钥立即不能使用。密钥不会删除，重新开启后未过期的可以继续用。',
      cancelText: '取消',
      okText: '关闭',
      onOk: () => switchTo(false),
    });

  const revoked = (request: Promise<unknown>) =>
    request
      .then(() => {
        message.success('已吊销');
      })
      .finally(loadKeys);

  const askToRevoke = (key: MCPReaderKey) =>
    Modal.confirm({
      title: '吊销密钥',
      content: wrap(
        `吊销「${readerOf(key)} · ${key.name}」？吊销后立即失效，不能恢复。`,
      ),
      cancelText: '取消',
      okText: '吊销',
      onOk: () => revoked(postRevokeMCPReaderKey({ kb_id, id: key.id })),
    });

  const askToRevokeAll = () =>
    Modal.confirm({
      title: '吊销全部密钥',
      content: `吊销这个知识库的全部读者密钥？共 ${keys?.active} 把，立即失效，不能恢复。读者需要重新领取。`,
      cancelText: '取消',
      okText: '全部吊销',
      onOk: () => revoked(postRevokeAllMCPReaderKeys({ kb_id })),
    });

  const retry = (again: () => void) => (
    <Button size='small' onClick={again}>
      重新读取
    </Button>
  );

  const { setting, access = {} } = loaded ?? {};
  const problem = setting && readerMcpProblem(setting, access);
  const on = !!setting?.enabled && !problem;
  const address = readerMcpAddress(access);

  return (
    <Box sx={{ width: '100%', maxWidth: 1000, margin: 'auto', pb: 4 }}>
      <SettingCardItem title='给读者：查阅已发布文档'>
        <Box sx={{ fontSize: 14, color: 'text.secondary' }}>
          读者用 Claude Code、Codex 等 AI
          工具搜索和阅读这个知识库。每人登录前台后领取自己的密钥，看到的内容不会超过本人在网页上能看到的。不能修改文档，也看不到草稿。
        </Box>
        <FormItem label='允许读者使用'>
          <Switch
            checked={!!setting?.enabled}
            // it can always be switched off
            disabled={asking || !setting || (!setting.enabled && !!problem)}
            slotProps={{ input: { 'aria-label': '允许读者使用' } }}
            onChange={(_, checked) => (checked ? askToAllow() : askToClose())}
          />
        </FormItem>
        <FormItem label='服务状态'>
          <Row>
            {loaded === undefined && <Chip size='small' label='读取中' />}
            {loaded === null && (
              <>
                <Chip
                  size='small'
                  variant='outlined'
                  color='error'
                  label='读取失败'
                />
                <Box>没有读到服务状态，不代表服务已关闭。</Box>
                {retry(() => {
                  setLoaded(undefined);
                  load();
                })}
              </>
            )}
            {loaded && (
              <>
                <Chip
                  size='small'
                  variant='outlined'
                  color={on ? 'success' : 'warning'}
                  label={on ? '已开启' : '已关闭'}
                />
                <Box>{problem}</Box>
              </>
            )}
          </Row>
        </FormItem>
        {loaded && (
          <FormItem label='服务地址'>
            {address ? (
              <ShowText text={[address]} noEllipsis forceCopy />
            ) : (
              <Row>
                还没有可用的网址。请先在「门户网站」里填写域名，或填写完整的「网址绝对路径前缀」。
              </Row>
            )}
          </FormItem>
        )}
        <FormItem label='读者怎么领密钥'>
          <Row>登录知识库前台，点右上角「连接 AI 工具」。</Row>
        </FormItem>
        <Stack
          direction='row'
          alignItems='center'
          justifyContent='space-between'
          sx={{ fontSize: 14 }}
        >
          已领取的密钥
          <Button
            size='small'
            color='error'
            disabled={!keys?.active}
            onClick={askToRevokeAll}
          >
            吊销全部密钥
          </Button>
        </Stack>
        {keys === null ? (
          <Row>
            没有读到密钥列表。
            {retry(() => {
              setKeys(undefined);
              loadKeys();
            })}
          </Row>
        ) : keys?.total ? (
          <Table
            columns={columns(askToRevoke)}
            dataSource={keys.data}
            rowKey='id'
            size='small'
            updateScrollTop={false}
            pagination={
              keys.total > 20 && {
                total: keys.total,
                page,
                pageSize,
                onChange: (to, size) => {
                  setPage(to);
                  setPageSize(size);
                },
              }
            }
          />
        ) : (
          keys && <Row>还没有读者领取密钥。</Row>
        )}
      </SettingCardItem>
    </Box>
  );
};

export default CardReaderMCP;
