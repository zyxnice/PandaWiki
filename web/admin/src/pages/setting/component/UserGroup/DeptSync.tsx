import {
  AuthGroupSyncStatus,
  getAuthGroupSyncStatus,
  setAuthGroupSync,
  startAuthGroupSync,
} from '@/request/authGroupSync';
import {
  SYNC_STATUS_TEXT,
  syncPendingLines,
  syncResultText,
} from '@/utils/authGroupSync';
import { Modal, message } from '@ctzhian/ui';
import {
  Alert,
  Box,
  Button,
  FormControlLabel,
  Stack,
  Switch,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useRef, useState } from 'react';

// how often a running round is asked about
const POLL_MS = 3000;

const STATUS_COLOR: Record<AuthGroupSyncStatus['status'], string> = {
  '': 'text.secondary',
  running: 'info.main',
  success: 'success.main',
  blocked: 'warning.main',
  failed: 'error.main',
};

const time = (t?: string | null) =>
  t ? dayjs(t).format('YYYY-MM-DD HH:mm:ss') : '';

interface DeptSyncProps {
  kb_id: string;
  /** groups and members may have changed */
  onChanged: () => void;
}

/**
 * Switch, state and manual start of the WeCom department sync of a
 * knowledge base. Use a key per knowledge base.
 */
const DeptSync = ({ kb_id, onChanged }: DeptSyncProps) => {
  const [status, setStatus] = useState<AuthGroupSyncStatus | null>(null);
  const [saving, setSaving] = useState(false);
  const [pendingOpen, setPendingOpen] = useState(false);
  // raised to load the status again
  const [version, setVersion] = useState(0);
  // finished_at of the round shown last; undefined before the first answer
  const shownRound = useRef<string | null | undefined>(undefined);
  const reload = () => setVersion(v => v + 1);

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    getAuthGroupSyncStatus({ kb_id }).then(
      res => {
        if (stopped) return;
        setStatus(res);
        if (res.status === 'running') {
          timer = setTimeout(reload, POLL_MS);
          return;
        }
        const finished = res.finished_at || null;
        if (
          shownRound.current !== undefined &&
          shownRound.current !== finished
        ) {
          onChanged();
        }
        shownRound.current = finished;
      },
      () => {
        // the request client already showed the error; a running round is
        // asked about again, less often (say the api restarts)
        if (!stopped && status?.status === 'running') {
          timer = setTimeout(reload, 5 * POLL_MS);
        }
      },
    );
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kb_id, version]);

  if (!status) return null;

  const { enabled, available } = status;
  const running = status.status === 'running';

  const run = (call: () => Promise<unknown>, done?: string) => {
    setSaving(true);
    return call()
      .then(() => {
        if (done) message.success(done);
      })
      .catch(() => {
        // the request client already showed the error
      })
      .finally(() => {
        setSaving(false);
        reload();
      });
  };

  const onSwitch = (next: boolean) => {
    Modal.confirm({
      title: next ? '开启部门同步' : '关闭部门同步',
      content: next
        ? '开启后马上同步一次，之后每小时自动同步：自建应用可见范围内的每个部门对应一个用户组，并为在职成员建好访客身份。只读取姓名、账号和部门，不读取手机号、邮箱和职务。'
        : '关闭后，同步来的用户组会清空成员并停用，只授权给这些用户组的文档将没有人能看到。授权记录会保留，再次开启后恢复。',
      okButtonProps: next ? undefined : { color: 'error' },
      onOk: () =>
        run(
          () =>
            setAuthGroupSync({ kb_id, enabled: next }).then(() => {
              if (!next) onChanged();
            }),
          next ? '已开启，正在同步' : '已关闭',
        ),
    });
  };

  return (
    <Stack gap={1} sx={{ mb: 1 }}>
      <Stack direction='row' alignItems='center' justifyContent='space-between'>
        <FormControlLabel
          sx={{ '.MuiFormControlLabel-label': { fontSize: 14 } }}
          control={
            <Switch
              size='small'
              sx={{ mx: 1 }}
              checked={enabled}
              disabled={saving || (!enabled && !available)}
              onChange={(_, checked) => onSwitch(checked)}
            />
          }
          label='每小时自动把企业微信部门同步为用户组'
        />
        {enabled && (
          <Button
            size='small'
            disabled={saving || running || !available}
            onClick={() => run(() => startAuthGroupSync({ kb_id }))}
          >
            {running ? '同步中…' : '立即同步'}
          </Button>
        )}
      </Stack>
      {!available && (
        <Alert severity='info'>
          {enabled
            ? '这个知识库现在没有开启企业微信登录，部门同步已暂停。'
            : '先保存并开启企业微信登录，才能开启部门同步。'}
        </Alert>
      )}
      {enabled && (
        <Box sx={{ fontSize: 13, lineHeight: '22px', color: 'text.secondary' }}>
          <Box>
            最近一次：
            <Box
              component='span'
              sx={{ color: STATUS_COLOR[status.status] || 'text.secondary' }}
            >
              {SYNC_STATUS_TEXT[status.status] ?? status.status}
            </Box>
            {status.status &&
              `，${status.trigger === 'manual' ? '手动' : '自动'}，${time(
                running ? status.started_at : status.finished_at,
              )}`}
          </Box>
          {status.last_success_at && (
            <Box>
              上次成功：{time(status.last_success_at)}，共 {status.departments}{' '}
              个部门、{status.members} 名在职成员；
              {syncResultText(status.result)}
            </Box>
          )}
        </Box>
      )}
      {enabled && status.message && (
        <Alert severity={status.status === 'blocked' ? 'warning' : 'error'}>
          {status.message}
          {status.pending && (
            <Button
              size='small'
              color='warning'
              sx={{ ml: 1, py: 0, whiteSpace: 'nowrap' }}
              onClick={() => setPendingOpen(true)}
            >
              查看差异
            </Button>
          )}
        </Alert>
      )}
      {status.pending && (
        <Modal
          title='部门或人数大幅减少'
          open={pendingOpen}
          width={600}
          okText='确认执行这一次'
          okButtonProps={{ color: 'error', disabled: saving || running }}
          onCancel={() => setPendingOpen(false)}
          onOk={() => {
            const confirm = status.pending!.token;
            setPendingOpen(false);
            run(() => startAuthGroupSync({ kb_id, confirm }));
          }}
        >
          <Stack gap={1.5} sx={{ fontSize: 14 }}>
            {syncPendingLines(status.pending).map(line => (
              <Box key={line} sx={{ wordBreak: 'break-word' }}>
                {line}
              </Box>
            ))}
            <Alert severity='warning'>
              请先确认企业微信里确实做了这样的调整，而不是自建应用的可见范围被改小。确认只对这一次的差异有效；执行前会重新读取一次，差异变了就不会执行。
            </Alert>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
};

export default DeptSync;
