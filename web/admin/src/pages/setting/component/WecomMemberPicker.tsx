import {
  Box,
  Button,
  Checkbox,
  Chip,
  CircularProgress,
  InputAdornment,
  Stack,
  TextField,
} from '@mui/material';
import { IconSousuo, IconShuaxin, IconXiala } from '@panda-wiki/icons';
import dayjs from 'dayjs';
import { ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import {
  getKBWecomDirectory,
  getKBWecomDirectoryMembers,
  postKBWecomDirectoryRefresh,
  WecomDirectory,
  WecomDirectoryDepartment,
  WecomDirectoryMember,
  WecomDirectoryMembers,
} from '@/request/wecom';
import {
  memberDetail,
  notPickableReason,
  requestErrorText,
  togglePicked,
  WECOM_BATCH_MAX,
} from '@/utils/wecomMember';

interface WecomMemberPickerProps {
  kbId: string;
  /** the members picked so far */
  picked: WecomDirectoryMember[];
  onChange: (picked: WecomDirectoryMember[]) => void;
  /** the userid way of adding, for members the directory does not show */
  onUseUserId: () => void;
  /** changed after members were added: the list is asked again */
  reloadKey?: number;
}

// what the list on the right shows
type View = { keyword: string } | { department: WecomDirectoryDepartment };

const SEARCH_DELAY_MS = 300;

// Picking members of the corp from the WeCom directory: search by name or
// userid, or open a department; several can be picked. The backend reads
// the directory with the self-built app, keeps it 10 minutes and shows only
// members who are active.
const WecomMemberPicker = ({
  kbId,
  picked,
  onChange,
  onUseUserId,
  reloadKey = 0,
}: WecomMemberPickerProps) => {
  const [directory, setDirectory] = useState<WecomDirectory | null>(null);
  const [dirLoading, setDirLoading] = useState(false);
  const [dirError, setDirError] = useState('');
  // a refresh failed while a directory is shown: it stays usable
  const [refreshError, setRefreshError] = useState('');
  const [keyword, setKeyword] = useState('');
  const [view, setView] = useState<View | null>(null);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const [result, setResult] = useState<WecomDirectoryMembers | null>(null);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState('');
  const [full, setFull] = useState(false);
  // only the answer to the latest request is shown
  const seq = useRef(0);
  // the selection as of now, for answers that arrive later
  const pickedRef = useRef(picked);
  pickedRef.current = picked;
  const directoryRef = useRef(directory);
  directoryRef.current = directory;

  const loadDirectory = (refresh: boolean) => {
    setDirLoading(true);
    setDirError('');
    setRefreshError('');
    const req = refresh
      ? postKBWecomDirectoryRefresh({ kb_id: kbId })
      : getKBWecomDirectory({ kb_id: kbId });
    req
      .then(res => {
        setDirectory(res);
        // the top level opened
        const ids = new Set(res.departments.map(d => d.id));
        setExpanded(
          new Set(
            res.departments.filter(d => !ids.has(d.parent_id)).map(d => d.id),
          ),
        );
      })
      .catch(err => {
        const text = requestErrorText(err, '读取企业微信通讯录失败');
        // the directory shown stays, with its search: the backend keeps
        // serving it until it expires
        if (directoryRef.current) {
          setRefreshError(text);
        } else {
          setDirError(text);
        }
      })
      .finally(() => setDirLoading(false));
  };

  useEffect(() => {
    if (kbId) loadDirectory(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kbId]);

  // typing searches the whole directory, after a short pause
  useEffect(() => {
    const kw = keyword.trim();
    if (!kw) {
      if (view && 'keyword' in view) setView(null);
      return;
    }
    const timer = setTimeout(() => setView({ keyword: kw }), SEARCH_DELAY_MS);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keyword]);

  useEffect(() => {
    if (!view || !directory) {
      setResult(null);
      setListError('');
      return;
    }
    const n = ++seq.current;
    setListLoading(true);
    setListError('');
    getKBWecomDirectoryMembers(
      'keyword' in view
        ? { kb_id: kbId, keyword: view.keyword }
        : { kb_id: kbId, department_id: view.department.id },
    )
      .then(res => {
        if (n !== seq.current) return;
        setResult(res);
        // members added meanwhile (by this dialog or someone else) leave
        // the selection
        const gone = new Set(
          res.members.filter(notPickableReason).map(m => m.wecom_userid),
        );
        const cur = pickedRef.current;
        if (cur.some(p => gone.has(p.wecom_userid))) {
          onChange(cur.filter(p => !gone.has(p.wecom_userid)));
        }
      })
      .catch(err => {
        if (n !== seq.current) return;
        setResult(null);
        // a failure is said as such: never shown as "nobody found"
        setListError(requestErrorText(err, '查询企业微信通讯录失败'));
      })
      .finally(() => {
        if (n === seq.current) setListLoading(false);
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, directory, kbId, reloadKey]);

  const children = useMemo(() => {
    const map = new Map<number, WecomDirectoryDepartment[]>();
    const ids = new Set((directory?.departments || []).map(d => d.id));
    for (const d of directory?.departments || []) {
      const parent = ids.has(d.parent_id) ? d.parent_id : 0;
      map.set(parent, [...(map.get(parent) || []), d]);
    }
    return map;
  }, [directory]);

  const toggle = (m: WecomDirectoryMember) => {
    const next = togglePicked(picked, m);
    if (next === null) {
      if (!notPickableReason(m)) setFull(true);
      return;
    }
    setFull(false);
    onChange(next);
  };

  const renderDepartments = (parent: number, depth: number): ReactNode =>
    (children.get(parent) || []).map(d => {
      const sub = children.get(d.id) || [];
      const open = expanded.has(d.id);
      const selected =
        !!view && 'department' in view && view.department.id === d.id;
      return (
        <Box key={d.id}>
          <Stack
            direction='row'
            alignItems='center'
            sx={{
              pl: depth * 1.5,
              pr: 1,
              height: 32,
              borderRadius: '6px',
              cursor: 'pointer',
              fontSize: 13,
              bgcolor: selected ? 'background.paper3' : 'transparent',
              fontWeight: selected ? 'bold' : 'normal',
              '&:hover': { bgcolor: 'background.paper3' },
            }}
            onClick={() => {
              setKeyword('');
              setView({ department: d });
            }}
          >
            <Box
              sx={{ width: 20, flexShrink: 0, display: 'flex' }}
              onClick={e => {
                if (!sub.length) return;
                e.stopPropagation();
                const next = new Set(expanded);
                if (open) next.delete(d.id);
                else next.add(d.id);
                setExpanded(next);
              }}
            >
              {sub.length > 0 && (
                <IconXiala
                  sx={{
                    fontSize: 16,
                    transform: open ? 'none' : 'rotate(-90deg)',
                  }}
                />
              )}
            </Box>
            <Box
              sx={{
                flex: 1,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
              title={d.name}
            >
              {d.name}
            </Box>
            <Box sx={{ color: 'text.tertiary', fontSize: 12, ml: 0.5 }}>
              {d.member_count}
            </Box>
          </Stack>
          {open && renderDepartments(d.id, depth + 1)}
        </Box>
      );
    });

  const pickedIds = new Set(picked.map(p => p.wecom_userid));

  const renderList = () => {
    if (listError) {
      return (
        <Box sx={{ p: 2, fontSize: 13, color: 'error.main' }}>
          {listError}
          <Box sx={{ color: 'text.secondary', mt: 1 }}>
            这不代表查无此人。可以稍后再试，或{' '}
            <Box
              component='span'
              sx={{ color: 'primary.main', cursor: 'pointer' }}
              onClick={onUseUserId}
            >
              按账号添加
            </Box>
            。
          </Box>
        </Box>
      );
    }
    if (!view) {
      return (
        <Box sx={{ p: 2, fontSize: 13, color: 'text.tertiary' }}>
          输入姓名或账号搜索，或在左侧选择部门
        </Box>
      );
    }
    if (listLoading && !result) {
      return (
        <Stack alignItems='center' sx={{ p: 3 }}>
          <CircularProgress size={20} />
        </Stack>
      );
    }
    if (!result) return null;
    if (result.members.length === 0) {
      return (
        <Box sx={{ p: 2, fontSize: 13, color: 'text.tertiary' }}>
          {'keyword' in view ? (
            <>
              通讯录里没有找到“{view.keyword}
              ”。只显示应用可见部门里在职且已激活的成员；单独加入应用可见范围、不在任何可见部门里的人也搜不到，可以{' '}
              <Box
                component='span'
                sx={{ color: 'primary.main', cursor: 'pointer' }}
                onClick={onUseUserId}
              >
                按账号添加
              </Box>
              。
            </>
          ) : (
            '这个部门（含下级部门）没有可以添加的成员。'
          )}
        </Box>
      );
    }
    return (
      <>
        {result.members.map(m => {
          const reason = notPickableReason(m);
          const checked = pickedIds.has(m.wecom_userid);
          return (
            <Stack
              key={m.wecom_userid}
              direction='row'
              alignItems='center'
              gap={1}
              data-testid={`wecom-member-${m.wecom_userid}`}
              sx={{
                px: 1,
                py: 0.5,
                borderRadius: '6px',
                cursor: reason ? 'default' : 'pointer',
                opacity: reason ? 0.6 : 1,
                '&:hover': {
                  bgcolor: reason ? undefined : 'background.paper3',
                },
              }}
              onClick={() => !reason && toggle(m)}
            >
              <Checkbox
                size='small'
                disabled={!!reason}
                checked={checked || m.added}
                sx={{ p: 0.5 }}
              />
              <Box sx={{ flex: 1, minWidth: 0 }}>
                <Box sx={{ fontSize: 14 }}>{m.name}</Box>
                <Box
                  sx={{
                    fontSize: 12,
                    color: 'text.tertiary',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }}
                  title={memberDetail(m)}
                >
                  {memberDetail(m)}
                </Box>
              </Box>
              {reason && (
                <Chip size='small' label={reason} sx={{ fontSize: 12 }} />
              )}
            </Stack>
          );
        })}
        {result.truncated && (
          <Box sx={{ p: 1, fontSize: 12, color: 'text.tertiary' }}>
            {'keyword' in view
              ? '匹配的人较多，只显示了前面一部分，请输入更完整的姓名或账号。'
              : '这个部门（含下级部门）人较多，只显示了前 100 人，请用搜索缩小范围。'}
          </Box>
        )}
      </>
    );
  };

  return (
    <Box>
      <Stack direction='row' gap={1} alignItems='center'>
        <TextField
          fullWidth
          autoFocus
          size='small'
          value={keyword}
          onChange={e => setKeyword(e.target.value)}
          placeholder='输入姓名或账号搜索'
          disabled={!directory}
          slotProps={{
            input: {
              startAdornment: (
                <InputAdornment position='start'>
                  <IconSousuo sx={{ fontSize: 16 }} />
                </InputAdornment>
              ),
            },
          }}
        />
        <Button
          size='small'
          variant='outlined'
          startIcon={<IconShuaxin sx={{ fontSize: 14 }} />}
          disabled={dirLoading}
          onClick={() => loadDirectory(true)}
          sx={{ flexShrink: 0 }}
        >
          刷新通讯录
        </Button>
      </Stack>
      <Box sx={{ fontSize: 12, color: 'text.tertiary', mt: 0.5 }}>
        {directory
          ? `通讯录 ${dayjs(directory.fetched_at).format('HH:mm')} 读取，共 ${directory.member_count} 人，10 分钟内不重复读取`
          : dirLoading
            ? '正在读取企业微信通讯录…'
            : ''}
      </Box>
      {refreshError && directory && (
        <Box
          data-testid='wecom-refresh-error'
          sx={{ fontSize: 12, color: 'error.main', mt: 0.5 }}
        >
          刷新失败：{refreshError}。下面仍是{' '}
          {dayjs(directory.fetched_at).format('HH:mm')} 读取的名单。
        </Box>
      )}
      {dirError ? (
        <Box
          sx={{
            mt: 1,
            p: 2,
            fontSize: 13,
            borderRadius: '8px',
            border: '1px solid',
            borderColor: 'divider',
          }}
        >
          <Box sx={{ color: 'error.main' }}>{dirError}</Box>
          <Box sx={{ color: 'text.secondary', mt: 1 }}>
            通讯录拉不到时，可以{' '}
            <Box
              component='span'
              sx={{ color: 'primary.main', cursor: 'pointer' }}
              onClick={onUseUserId}
            >
              按账号添加
            </Box>
            。
          </Box>
        </Box>
      ) : (
        <Stack
          direction='row'
          sx={{
            mt: 1,
            height: 320,
            border: '1px solid',
            borderColor: 'divider',
            borderRadius: '8px',
            overflow: 'hidden',
          }}
        >
          <Box
            sx={{
              width: 220,
              flexShrink: 0,
              overflowY: 'auto',
              p: 1,
              borderRight: '1px solid',
              borderColor: 'divider',
            }}
          >
            {dirLoading && !directory ? (
              <Stack alignItems='center' sx={{ p: 3 }}>
                <CircularProgress size={20} />
              </Stack>
            ) : directory && directory.departments.length === 0 ? (
              <Box sx={{ fontSize: 12, color: 'text.tertiary', p: 1 }}>
                应用可见范围里没有部门
              </Box>
            ) : (
              renderDepartments(0, 0)
            )}
          </Box>
          <Box sx={{ flex: 1, overflowY: 'auto', p: 1 }}>{renderList()}</Box>
        </Stack>
      )}
      {directory?.all_in_root && (
        <Box sx={{ fontSize: 12, color: 'warning.main', mt: 0.5 }}>
          企业微信把所有人都报在根部门，部门信息可能不完整，请优先用姓名搜索。
        </Box>
      )}
      <Stack
        direction='row'
        alignItems='center'
        flexWrap='wrap'
        gap={1}
        sx={{ mt: 1.5, minHeight: 28 }}
      >
        <Box sx={{ fontSize: 13, color: 'text.secondary' }}>
          已选 {picked.length}/{WECOM_BATCH_MAX} 人
        </Box>
        {picked.map(p => (
          <Chip
            key={p.wecom_userid}
            size='small'
            label={`${p.name}（${p.wecom_userid}）`}
            onDelete={() => toggle(p)}
          />
        ))}
      </Stack>
      {full && (
        <Box sx={{ fontSize: 12, color: 'warning.main', mt: 0.5 }}>
          一次最多添加 {WECOM_BATCH_MAX} 人，请先添加已选的人。
        </Box>
      )}
      <Box
        sx={{
          fontSize: 12,
          lineHeight: '20px',
          color: 'text.secondary',
          mt: 1,
        }}
      >
        只能看到企业微信自建应用可见部门里的成员（选部门时包含下级部门），离职、停用和未激活的人不显示；单独加入可见范围、不在任何可见部门里的人搜不到，请按账号添加。添加后对方以普通用户身份用企业微信登录后台，只能看到被添加的知识库。
        <Box
          component='span'
          sx={{ color: 'text.tertiary', cursor: 'pointer', ml: 1 }}
          onClick={onUseUserId}
        >
          找不到人？按账号添加
        </Box>
      </Box>
    </Box>
  );
};

export default WecomMemberPicker;
