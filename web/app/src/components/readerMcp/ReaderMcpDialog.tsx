import { useStore } from '@/provider';
import {
  getReaderKeys,
  postReaderKey,
  postRevokeReaderKey,
  type NewReaderKey,
  type ReaderKey,
  type ReaderKeys,
} from '@/request/readerMcp';
import {
  READER_KEY_DAYS,
  READER_KEY_FULL,
  READER_KEY_LIMIT,
  READER_MCP_OFF,
  READER_MCP_SIGNED_OUT,
  readerKeyNameError,
  readerMcpError,
  readerMcpUrl,
} from '@/utils/readerMcp';
import { message } from '@ctzhian/ui';
import CloseIcon from '@mui/icons-material/Close';
import {
  Alert,
  Box,
  Button,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControl,
  FormControlLabel,
  FormLabel,
  IconButton,
  Radio,
  RadioGroup,
  Stack,
  TextField,
  useMediaQuery,
  useTheme,
} from '@mui/material';
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn';
import relativeTime from 'dayjs/plugin/relativeTime';
import { useCallback, useEffect, useState } from 'react';
import KeyCreated from './KeyCreated';

dayjs.extend(relativeTime);

const NOT_READ = '没有读到密钥，请稍后重新读取。';
const MAYBE_CREATED =
  '没有收到服务器的回应，密钥可能已经创建。请刷新列表，吊销不认识的那一把，再重新创建。';
const MAYBE_REVOKED = '没有收到服务器的回应，请刷新列表，看密钥是否还在。';
const NO_ADDRESS =
  '用现在这个网址不能连接 AI 工具，请改用知识库的正式网址打开。';

const KeyRow = ({
  item,
  onRevoke,
}: {
  item: ReaderKey;
  onRevoke: () => void;
}) => {
  const expired = item.status === 'expired';
  return (
    <Stack
      component='li'
      direction='row'
      alignItems='center'
      gap={1}
      sx={{ py: 1, borderBottom: '1px solid', borderColor: 'divider' }}
    >
      <Box sx={{ flex: 1, minWidth: 0, overflowWrap: 'anywhere' }}>
        <Box sx={{ fontSize: 14 }}>{item.name}</Box>
        <Stack
          direction='row'
          flexWrap='wrap'
          columnGap={2}
          sx={{ fontSize: 12, lineHeight: '20px', color: 'text.secondary' }}
        >
          <code>{item.token_prefix}…</code>
          <span>
            {dayjs(item.expires_at).format('YYYY-MM-DD')}{' '}
            {expired ? '已过期' : '到期'}
          </span>
          <span>
            {item.last_used_at
              ? `最后使用：${dayjs(item.last_used_at).locale('zh-cn').fromNow()}`
              : '从未使用'}
          </span>
        </Stack>
      </Box>
      {!expired && (
        <Button
          size='small'
          color='error'
          aria-label={`吊销 ${item.name}`}
          onClick={onRevoke}
        >
          吊销
        </Button>
      )}
    </Stack>
  );
};

const Confirm = ({
  text,
  cancel,
  ok,
  busy = false,
  onCancel,
  onOk,
}: {
  text: string;
  cancel: string;
  ok: string;
  busy?: boolean;
  onCancel: () => void;
  onOk: () => void;
}) => (
  <Dialog
    open
    role='alertdialog'
    aria-labelledby='reader-mcp-confirm'
    maxWidth='xs'
    onClose={() => !busy && onCancel()}
  >
    <DialogContent
      id='reader-mcp-confirm'
      sx={{ fontSize: 14, overflowWrap: 'anywhere' }}
    >
      {text}
    </DialogContent>
    <DialogActions>
      <Button autoFocus disabled={busy} onClick={onCancel}>
        {cancel}
      </Button>
      <Button color='error' loading={busy} onClick={onOk}>
        {ok}
      </Button>
    </DialogActions>
  </Dialog>
);

/** 「连接 AI 工具」：读者查看、新建和吊销自己的只读 MCP 密钥 */
const ReaderMcpDialog = ({ onClose }: { onClose: () => void }) => {
  const { kbDetail } = useStore();
  const fullScreen = useMediaQuery(useTheme().breakpoints.down('sm'), {
    noSsr: true,
  });
  // undefined 读取中，null 没读到
  const [data, setData] = useState<ReaderKeys | null>();
  const [error, setError] = useState('');
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState('');
  const [nameError, setNameError] = useState('');
  const [days, setDays] = useState<number>(90);
  // 完整的密钥只在这里，弹窗关闭就没有了
  const [created, setCreated] = useState<NewReaderKey | null>(null);
  const [leaving, setLeaving] = useState(false);
  const [revoking, setRevoking] = useState<ReaderKey | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(
    () =>
      getReaderKeys()
        .then(res => {
          if (!res) throw new Error('no list in the answer');
          setData(res);
        })
        .catch(err => {
          setData(null);
          // 前面的操作失败的原因更要紧
          setError(before => before || readerMcpError(err, NOT_READ));
        }),
    [],
  );
  useEffect(() => {
    load();
  }, [load]);

  const reload = () => {
    setError('');
    setData(undefined);
    load();
  };

  /** 发送时按钮不能再点；失败时回到列表，说明原因，并重新读取 */
  const send = async (
    request: () => Promise<void>,
    unknown: string,
  ): Promise<void> => {
    setBusy(true);
    setError('');
    try {
      await request();
    } catch (err) {
      const text = readerMcpError(err, unknown);
      setCreating(false);
      // 这两种情况重新读取后列表里会说明
      setError([READER_MCP_OFF, READER_KEY_FULL].includes(text) ? '' : text);
      if (text !== READER_MCP_SIGNED_OUT) await load();
    } finally {
      setBusy(false);
      setRevoking(null);
    }
  };

  const create = () => {
    const problem = readerKeyNameError(name);
    setNameError(problem);
    if (problem) return;
    send(async () => {
      const key = await postReaderKey({
        name: name.trim(),
        expires_in_days: days,
      });
      // 例如中间的网关回了一个网页：密钥可能已经创建，但拿不到了
      if (!key?.token) throw new Error('no key in the answer');
      setCreated(key);
      setCreating(false);
      setName('');
    }, MAYBE_CREATED);
  };

  const revoke = (key: ReaderKey) =>
    send(async () => {
      await postRevokeReaderKey({ id: key.id });
      message.success('已吊销');
      await load();
    }, MAYBE_REVOKED);

  const close = () => {
    if (busy) return; // 新建的密钥只在这次回应里
    if (created) setLeaving(true);
    else onClose();
  };

  const url = data
    ? readerMcpUrl(window.location.origin, data.host_served, kbDetail?.base_url)
    : '';
  const keys = data?.keys.filter(it => it.status !== 'revoked') ?? [];
  const full =
    keys.filter(it => it.status === 'active').length >= READER_KEY_LIMIT;

  const list = (
    <Stack gap={2} sx={{ fontSize: 14 }}>
      <Box>
        在 Claude Code、Codex
        等工具里搜索和阅读这个知识库。工具能看到的内容不会超过你在网页上能看到的，也不能修改文档。
      </Box>
      <Box>文档内容会发送到你使用的 AI 工具，请遵守公司的信息安全规定。</Box>
      {error && (
        <Alert
          severity='error'
          action={
            error === READER_MCP_SIGNED_OUT ? (
              // 重新打开页面时会转到登录页，登录后回到这里
              <Button size='small' onClick={() => window.location.reload()}>
                重新登录
              </Button>
            ) : (
              <Button size='small' onClick={reload}>
                {data ? '刷新列表' : '重新读取'}
              </Button>
            )
          }
        >
          {error}
        </Alert>
      )}
      {data === undefined && (
        <CircularProgress size={24} aria-label='读取中' sx={{ mx: 'auto' }} />
      )}
      {data && (
        <>
          {!data.enabled && <Alert severity='info'>{READER_MCP_OFF}</Alert>}
          <Box>
            <Box sx={{ fontWeight: 'bold' }}>我的密钥</Box>
            {keys.length ? (
              <Box component='ul' sx={{ m: 0, p: 0, listStyle: 'none' }}>
                {keys.map(it => (
                  <KeyRow
                    key={it.id}
                    item={it}
                    onRevoke={() => setRevoking(it)}
                  />
                ))}
              </Box>
            ) : (
              <Box sx={{ mt: 1, color: 'text.secondary' }}>你还没有密钥。</Box>
            )}
          </Box>
          {data.enabled && (full || !url) && (
            <Box sx={{ color: 'text.secondary' }}>
              {url ? READER_KEY_FULL : NO_ADDRESS}
            </Box>
          )}
          {data.enabled && (
            <Button
              variant='contained'
              disabled={full || !url}
              sx={{ alignSelf: 'flex-start' }}
              onClick={() => setCreating(true)}
            >
              新建密钥
            </Button>
          )}
        </>
      )}
    </Stack>
  );

  const form = (
    <Stack
      component='form'
      id='reader-mcp-form'
      gap={2}
      onSubmit={e => {
        e.preventDefault();
        create();
      }}
    >
      <TextField
        autoFocus
        fullWidth
        label='名称'
        placeholder='例如：办公电脑'
        value={name}
        error={!!nameError}
        helperText={nameError}
        slotProps={{ inputLabel: { shrink: true } }}
        sx={{ mt: 1 }}
        onChange={e => {
          setName(e.target.value);
          setNameError('');
        }}
      />
      <FormControl>
        <FormLabel id='reader-mcp-days'>有效期</FormLabel>
        <RadioGroup
          row
          aria-labelledby='reader-mcp-days'
          value={days}
          onChange={e => setDays(Number(e.target.value))}
        >
          {READER_KEY_DAYS.map(it => (
            <FormControlLabel
              key={it}
              value={it}
              control={<Radio size='small' />}
              label={`${it} 天`}
            />
          ))}
        </RadioGroup>
      </FormControl>
    </Stack>
  );

  return (
    <>
      <Dialog
        open
        fullWidth
        maxWidth='sm'
        fullScreen={fullScreen}
        aria-labelledby='reader-mcp-title'
        onClose={close}
      >
        <DialogTitle
          id='reader-mcp-title'
          sx={{ pr: 7, fontSize: 16, fontWeight: 600 }}
        >
          {creating ? '新建密钥' : '连接 AI 工具'}
        </DialogTitle>
        <IconButton
          aria-label='关闭'
          disabled={busy}
          onClick={close}
          sx={{ position: 'absolute', right: 12, top: 12 }}
        >
          <CloseIcon sx={{ fontSize: 20 }} />
        </IconButton>
        <DialogContent>
          {created ? (
            <KeyCreated created={created} url={url} />
          ) : creating ? (
            form
          ) : (
            list
          )}
        </DialogContent>
        {created && (
          <DialogActions sx={{ px: 3, pb: 2 }}>
            <Button variant='contained' onClick={onClose}>
              我已保存
            </Button>
          </DialogActions>
        )}
        {creating && (
          <DialogActions sx={{ px: 3, pb: 2 }}>
            <Button disabled={busy} onClick={() => setCreating(false)}>
              取消
            </Button>
            <Button
              type='submit'
              form='reader-mcp-form'
              variant='contained'
              loading={busy}
            >
              创建
            </Button>
          </DialogActions>
        )}
      </Dialog>
      {leaving && (
        <Confirm
          text='密钥关闭后不能再查看。确定已经保存了吗？'
          cancel='返回'
          ok='已保存，关闭'
          onCancel={() => setLeaving(false)}
          onOk={onClose}
        />
      )}
      {revoking && (
        <Confirm
          text={`吊销「${revoking.name}」？使用它的工具会立即断开，不能恢复。`}
          cancel='取消'
          ok='吊销'
          busy={busy}
          onCancel={() => setRevoking(null)}
          onOk={() => revoke(revoking)}
        />
      )}
    </>
  );
};

export default ReaderMcpDialog;
