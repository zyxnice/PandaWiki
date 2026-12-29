// "分享": the external share links of a knowledge base (system administrators
// can also look at one other or all knowledge bases). The switch "允许对外分享"
// (full control only), counters, filters, and per link: copy, change, disable,
// enable, delete and its records. Expired and disabled links stay listed.
// Links that show content open only to some members ("部分开放", chosen by
// full control) are marked and can be filtered. The backend decides who may
// do what (can_manage, can_change, copyable, ip_visible); this page only
// hides what would be refused. Rules:
// docs/adr/ADR-0002-external-share-links.md.
import NoData from '@/assets/images/nodata.png';
import Card from '@/components/Card';
import ShareLinkDialog from '@/components/ShareLinkDialog';
import { tableSx } from '@/constant/styles';
import { getApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import {
  getShareLinks,
  getShareLinkSecret,
  getShareLinkSetting,
  postDeleteShareLink,
  postDisableShareLinks,
  postEnableShareLink,
  putShareLinkSetting,
  ShareLinkItem,
  ShareLinkList,
  ShareLinkListQuery,
  ShareLinkSetting,
} from '@/request/shareLinks';
import { ConstsUserRole } from '@/request/types';
import { useAppSelector } from '@/store';
import { copyText } from '@/utils';
import {
  expiryText,
  formatShareTime,
  openForever,
  PARTIAL_LABEL,
  PARTIAL_SHORT,
  SHARE_LINK_ACCESS,
  SHARE_LINK_STATUS,
  shareLinkCopyText,
  shareLinkUrl,
  shareSiteOf,
} from '@/utils/shareLinks';
import { Ellipsis, message, Modal, Table } from '@ctzhian/ui';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import {
  Alert,
  Box,
  Button,
  ButtonBase,
  Chip,
  Menu,
  MenuItem,
  Select,
  Stack,
  Switch,
  TextField,
  Tooltip,
} from '@mui/material';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import ShareLinkRecords from './ShareLinkRecords';

/** the knowledge base looked at: one id, or ALL (system administrators) */
const ALL = '*';
/** the choice of the creator filter for creators without access */
const LOST = '*lost';
const CREATOR_LOST = '创建人已无权限';

type Filters = Omit<ShareLinkListQuery, 'kb_id'>;

const emptyFilters: Filters = {
  status: '',
  access: '',
  creator_id: '',
  partial: '',
  creator_access: '',
  query: '',
  sort: 'created_at',
  order: 'desc',
  page: 1,
  per_page: 20,
};

const Counter = ({
  label,
  value,
  color,
}: {
  label: string;
  value: number;
  color?: string;
}) => (
  <Stack
    sx={{
      px: 2,
      py: 1,
      borderRadius: '8px',
      bgcolor: 'background.paper3',
      minWidth: 110,
    }}
  >
    <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>{label}</Box>
    <Box sx={{ fontSize: 20, fontWeight: 'bold', color }}>{value}</Box>
  </Stack>
);

const ShareLinks = () => {
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const { kb_id, kbList, user } = useAppSelector(state => state.config);
  const isAdmin = user.role === ConstsUserRole.UserRoleAdmin;
  const [scope, setScope] = useState(kb_id);
  const [filters, setFilters] = useState<Filters>(emptyFilters);
  // only the links of one folder or document (?node_id= from the document tree)
  const [nodeId, setNodeId] = useState(params.get('node_id') || '');
  const [search, setSearch] = useState('');
  const [list, setList] = useState<ShareLinkList | null>(null);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const [setting, setSetting] = useState<ShareLinkSetting | null>(null);
  const [editing, setEditing] = useState<ShareLinkItem | null>(null);
  const [records, setRecords] = useState<{
    link: ShareLinkItem | null;
  } | null>(null);
  const [menu, setMenu] = useState<{
    el: HTMLElement;
    link: ShareLinkItem;
    copy?: boolean;
  } | null>(null);
  const lastRequest = useRef(0);
  // the address of the site of each knowledge base, for copying
  const sites = useRef(new Map<string, Promise<string>>());

  // another knowledge base chosen in the sidebar
  useEffect(() => {
    setScope(kb_id);
    setFilters(f => ({ ...f, creator_id: '', creator_access: '', page: 1 }));
  }, [kb_id]);

  const one = scope !== ALL ? scope : '';

  // another scope: nothing of the one before stays on the page, so no link
  // of it can be selected or disabled while the new list loads, nor after
  // it failed to load
  useEffect(() => {
    lastRequest.current++;
    setList(null);
    setSelected([]);
  }, [scope]);

  const loadSetting = useCallback(() => {
    setSetting(null);
    if (!one) return;
    getShareLinkSetting({ kb_id: one }).then(setSetting);
  }, [one]);
  useEffect(loadSetting, [loadSetting]);

  const load = useCallback(async () => {
    if (!scope) return;
    const request = ++lastRequest.current;
    setLoading(true);
    try {
      const res = await getShareLinks(
        { ...filters, kb_id: one, ...(nodeId && { node_id: nodeId }) },
        // another knowledge base than the one of the sidebar, or all of them
        isAdmin && scope !== kb_id,
      );
      if (request !== lastRequest.current) return;
      const pages = Math.max(1, Math.ceil(res.total / filters.per_page));
      if (filters.page > pages) {
        setFilters(f => ({ ...f, page: pages }));
        return;
      }
      setList(res);
      setSelected([]);
    } finally {
      if (request === lastRequest.current) setLoading(false);
    }
  }, [scope, one, kb_id, isAdmin, filters, nodeId]);
  useEffect(() => {
    load();
  }, [load]);

  const siteOf = (kb: string) => {
    let site = sites.current.get(kb);
    if (!site) {
      site = getApiV1KnowledgeBaseDetail({ id: kb }).then(res =>
        shareSiteOf(res.access_settings),
      );
      site.catch(() => sites.current.delete(kb));
      sites.current.set(kb, site);
    }
    return site;
  };

  const copy = async (link: ShareLinkItem, withPassword: boolean) => {
    const [secret, site] = await Promise.all([
      getShareLinkSecret({ kb_id: link.kb_id, id: link.id }),
      siteOf(link.kb_id),
    ]);
    if (!site) {
      message.warning(
        '知识库还没有设置前台访问地址，请先在「设置 - 前台网站」里填写。',
      );
      return;
    }
    if (!secret.token) {
      message.warning('这个链接无法再显示（部署密钥换过），请重新创建。');
      return;
    }
    if (withPassword && !secret.password) {
      message.warning(
        '密码无法再显示（部署密钥换过），请修改为新密码后再复制。',
      );
      return;
    }
    copyText(
      shareLinkCopyText(
        link.node_name,
        shareLinkUrl(site, secret.token),
        withPassword ? secret.password : '',
      ),
    );
  };

  const switchKB = (enabled: boolean) => {
    if (!one) return;
    Modal.confirm({
      title: enabled ? '允许对外分享？' : '关闭对外分享？',
      content: enabled
        ? '打开后，文档管理和完全控制权限的成员可以把已发布的目录或文档分享给外部人员。之前因关闭而失效的链接，未过期、未停用的会恢复。'
        : '关闭后，这个知识库的所有分享链接立即失效，已打开的页面也无法继续查看。链接不会删除，重新打开后未过期、未停用的会恢复。',
      okText: enabled ? '打开' : '关闭',
      onOk: () =>
        putShareLinkSetting({ kb_id: one, enabled }).then(() => {
          message.success(enabled ? '已打开' : '已关闭');
          loadSetting();
          load();
        }),
    });
  };

  const disable = (links: ShareLinkItem[]) => {
    if (!links.length) return;
    const kb = links[0].kb_id;
    Modal.confirm({
      title:
        links.length > 1
          ? `停用 ${links.length} 条分享链接？`
          : '停用分享链接？',
      content:
        '停用后链接立即失效，已打开的页面也无法继续查看。链接会留在列表里，可以恢复。',
      okText: '停用',
      onOk: () =>
        postDisableShareLinks({ kb_id: kb, ids: links.map(it => it.id) }).then(
          res => {
            if (res.skipped?.length)
              message.warning(
                `已停用 ${res.done} 条，${res.skipped.length} 条未停用：${res.skipped[0].reason}`,
              );
            else message.success('已停用');
            load();
          },
        ),
    });
  };

  const enable = (link: ShareLinkItem) =>
    postEnableShareLink({ kb_id: link.kb_id, id: link.id }).then(() => {
      message.success('已恢复');
      load();
    });

  const remove = (link: ShareLinkItem) =>
    Modal.confirm({
      title: '删除分享链接？',
      content: `删除后「${link.node_name}」的这个链接永久失效，不能恢复，访问记录一并删除；操作记录会保留。`,
      okText: '删除',
      okButtonProps: { color: 'error' },
      onOk: () =>
        postDeleteShareLink({ kb_id: link.kb_id, id: link.id }).then(() => {
          message.success('已删除');
          load();
        }),
    });

  // a document of the knowledge base in the sidebar opens in the editor
  const openable = (it: ShareLinkItem) =>
    it.kb_id === kb_id && it.node_type === 2 && it.status !== 'unavailable';

  const columns: ColumnType<ShareLinkItem>[] = [
    {
      title: '名称',
      dataIndex: 'node_name',
      render: (name: string, it: ShareLinkItem) => (
        <Stack sx={{ minWidth: 200 }}>
          <Stack direction={'row'} alignItems={'center'} gap={0.5}>
            {openable(it) ? (
              <ButtonBase
                disableRipple
                sx={{ color: 'primary.main', minWidth: 0 }}
                onClick={() => navigate(`/doc/editor/${it.node_id}`)}
              >
                <Ellipsis>{name || '（已删除）'}</Ellipsis>
              </ButtonBase>
            ) : (
              <Ellipsis>{name || '（已删除）'}</Ellipsis>
            )}
            {openForever(it) && (
              <Tooltip title='任何拿到链接的人都能一直查看，不需要密码'>
                <Chip
                  size='small'
                  color='error'
                  label='永久匿名'
                  sx={{ flexShrink: 0 }}
                />
              </Tooltip>
            )}
            {it.include_partial && (
              <Tooltip
                title={`这条链接${PARTIAL_LABEL}（由完全控制权限或系统管理员确认），拿到链接的人都能看到；「完全禁止」的不会显示。只有完全控制权限和系统管理员能修改、恢复或复制。`}
              >
                <Chip
                  size='small'
                  color='warning'
                  label={PARTIAL_SHORT}
                  sx={{ flexShrink: 0 }}
                />
              </Tooltip>
            )}
          </Stack>
          <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
            <Ellipsis>
              {it.node_type === 1 ? '目录' : '文档'} ·{' '}
              {scope === ALL && `${it.kb_name} / `}
              {it.location || '-'}
              <Box
                component='span'
                sx={{ fontFamily: 'monospace', ml: 1 }}
                title='链接标识的开头'
              >
                {it.token_prefix}…
              </Box>
            </Ellipsis>
          </Box>
        </Stack>
      ),
    },
    {
      title: '可见文档',
      dataIndex: 'visible_docs',
      width: 90,
      render: (n: number, it: ShareLinkItem) =>
        it.status === 'unknown' ? '—' : n,
    },
    {
      title: '访问方式',
      dataIndex: 'access',
      width: 90,
      render: (a: ShareLinkItem['access']) => (
        <Box sx={{ whiteSpace: 'nowrap' }}>{SHARE_LINK_ACCESS[a] || a}</Box>
      ),
    },
    {
      title: '有效期',
      dataIndex: 'expires_at',
      width: 140,
      render: (_: unknown, it: ShareLinkItem) => (
        <Box sx={{ whiteSpace: 'nowrap' }}>{expiryText(it)}</Box>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 116,
      render: (s: ShareLinkItem['status']) => {
        const st = SHARE_LINK_STATUS[s];
        return (
          <Tooltip title={st?.hint || ''}>
            <Chip
              size='small'
              variant='outlined'
              color={st?.color || 'default'}
              label={st?.label || s}
            />
          </Tooltip>
        );
      },
    },
    {
      title: '创建',
      dataIndex: 'created_at',
      width: 136,
      render: (t: string, it: ShareLinkItem) => (
        <>
          <Ellipsis>{it.creator_name || '-'}</Ellipsis>
          {it.creator_without_access && (
            <Tooltip title='创建人已没有这个知识库的文档管理权限，或账号已删除；链接仍然有效，请确认是否还需要'>
              <Box
                sx={{
                  fontSize: 12,
                  color: 'warning.main',
                  whiteSpace: 'nowrap',
                }}
              >
                {CREATOR_LOST}
              </Box>
            </Tooltip>
          )}
          <Box
            sx={{ fontSize: 12, color: 'text.tertiary', whiteSpace: 'nowrap' }}
          >
            {formatShareTime(t)}
          </Box>
        </>
      ),
    },
    {
      title: '访问',
      dataIndex: 'visit_count',
      width: 140,
      render: (n: number, it: ShareLinkItem) => (
        <>
          <Box>
            {n} 次
            {it.password_failures > 0 && (
              <Box component='span' sx={{ color: 'warning.main', ml: 0.5 }}>
                密码错 {it.password_failures} 次
              </Box>
            )}
          </Box>
          <Box
            sx={{ fontSize: 12, color: 'text.tertiary', whiteSpace: 'nowrap' }}
          >
            {it.last_visited_at
              ? `最近 ${formatShareTime(it.last_visited_at)}`
              : '从未访问'}
          </Box>
        </>
      ),
    },
    {
      title: '操作',
      dataIndex: 'id',
      width: 184,
      render: (_: string, it: ShareLinkItem) => (
        // room on the right: "更多" is not at the edge of the card
        <Stack direction={'row'} gap={1} sx={{ whiteSpace: 'nowrap', pr: 2 }}>
          {it.copyable && (
            <ButtonBase
              disableRipple
              sx={{ color: 'primary.main' }}
              onClick={e =>
                it.access === 'password' && it.password_copyable
                  ? setMenu({ el: e.currentTarget, link: it, copy: true })
                  : copy(it, false)
              }
            >
              复制
            </ButtonBase>
          )}
          {it.can_change && (
            <ButtonBase
              disableRipple
              sx={{ color: 'primary.main' }}
              onClick={() => setEditing(it)}
            >
              修改
            </ButtonBase>
          )}
          <ButtonBase
            disableRipple
            sx={{ color: 'primary.main' }}
            onClick={() => setRecords({ link: it })}
          >
            记录
          </ButtonBase>
          {it.can_manage && (
            <ButtonBase
              disableRipple
              sx={{ color: 'text.secondary' }}
              onClick={e => setMenu({ el: e.currentTarget, link: it })}
            >
              更多
            </ButtonBase>
          )}
        </Stack>
      ),
    },
  ];

  const summary = list?.summary;
  const selectedLinks = (list?.data || []).filter(it =>
    selected.includes(it.id),
  );
  const setFilter = (change: Partial<Filters>) =>
    setFilters(f => ({ ...f, ...change, page: 1 }));

  return (
    <Stack gap={2}>
      <Card>
        <Stack gap={2} sx={{ p: 2, px: 3 }}>
          <Stack
            direction={'row'}
            alignItems={'center'}
            justifyContent={'space-between'}
            flexWrap={'wrap'}
            gap={2}
          >
            <Stack direction={'row'} alignItems={'center'} gap={2}>
              <Box sx={{ fontWeight: 'bold' }}>对外分享</Box>
              {isAdmin && (
                <Select
                  size='small'
                  value={scope}
                  onChange={e => {
                    setScope(e.target.value);
                    setFilter({ creator_id: '' });
                  }}
                  inputProps={{ 'aria-label': '知识库' }}
                  sx={{ minWidth: 180 }}
                >
                  <MenuItem value={ALL}>全部知识库</MenuItem>
                  {(kbList || []).map(kb => (
                    <MenuItem key={kb.id} value={kb.id}>
                      {kb.name}
                    </MenuItem>
                  ))}
                </Select>
              )}
            </Stack>
            {one && setting && (
              <Stack direction={'row'} alignItems={'center'} gap={1}>
                <Box sx={{ fontSize: 14 }}>允许对外分享</Box>
                <Switch
                  checked={setting.enabled}
                  disabled={!setting.can_change || !setting.available}
                  slotProps={{ input: { 'aria-label': '允许对外分享' } }}
                  onChange={(_, checked) => switchKB(checked)}
                />
              </Stack>
            )}
          </Stack>
          {one && setting && !setting.available && (
            <Alert severity='error'>
              {setting.unavailable ||
                '部署的 JWT_SECRET 不能用于对外分享，请联系部署管理员。'}
            </Alert>
          )}
          {one && setting?.available && !setting.enabled && (
            <Alert severity='info'>
              这个知识库没有打开「允许对外分享」：不能创建分享链接，已有的链接都无法访问。
              {setting.can_change
                ? '打开后，未过期、未停用的链接会恢复。'
                : '只有完全控制权限的成员可以打开。'}
            </Alert>
          )}
          <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
            在「文档」页的目录或文档菜单里选择「对外分享」创建链接。外部人员不用登录，只能看到分享的已发布内容。
          </Box>
          {summary && (
            <Stack direction={'row'} gap={1.5} flexWrap={'wrap'}>
              <Counter label='有效链接' value={summary.active} />
              <Counter label='其中匿名' value={summary.anonymous} />
              <Counter label='其中永久' value={summary.permanent} />
              <Counter
                label='永久且匿名'
                value={summary.open_forever}
                color={summary.open_forever ? 'error.main' : undefined}
              />
              <Counter
                label='3 天内到期'
                value={summary.expiring_soon}
                color={summary.expiring_soon ? 'warning.main' : undefined}
              />
              <Counter
                label={PARTIAL_SHORT}
                value={summary.partial}
                color={summary.partial ? 'warning.main' : undefined}
              />
              {summary.creator_without_access > 0 && (
                <Counter
                  label={CREATOR_LOST}
                  value={summary.creator_without_access}
                  color='warning.main'
                />
              )}
              {summary.unknown > 0 && (
                <Box
                  sx={{
                    alignSelf: 'center',
                    fontSize: 12,
                    color: 'warning.main',
                  }}
                >
                  有 {summary.unknown} 条暂时查不到，上面的数字不含这些
                </Box>
              )}
            </Stack>
          )}
        </Stack>
      </Card>

      <Card>
        <Stack
          direction={'row'}
          gap={1.5}
          flexWrap={'wrap'}
          alignItems={'center'}
          sx={{ p: 2, px: 3 }}
        >
          <TextField
            size='small'
            placeholder='按名称搜索'
            value={search}
            onChange={e => setSearch(e.target.value)}
            onKeyDown={e => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing)
                setFilter({ query: search.trim() });
            }}
            onBlur={() =>
              search.trim() !== filters.query &&
              setFilter({ query: search.trim() })
            }
            inputProps={{ 'aria-label': '按名称搜索' }}
            sx={{ width: 200 }}
          />
          <Select
            size='small'
            displayEmpty
            value={filters.status}
            onChange={e =>
              setFilter({ status: e.target.value as Filters['status'] })
            }
            inputProps={{ 'aria-label': '状态' }}
            sx={{ minWidth: 130 }}
          >
            <MenuItem value=''>全部状态</MenuItem>
            {Object.entries(SHARE_LINK_STATUS).map(([k, v]) => (
              <MenuItem key={k} value={k}>
                {v.label}
              </MenuItem>
            ))}
          </Select>
          <Select
            size='small'
            displayEmpty
            value={filters.access}
            onChange={e =>
              setFilter({ access: e.target.value as Filters['access'] })
            }
            inputProps={{ 'aria-label': '访问方式' }}
            sx={{ minWidth: 150 }}
          >
            <MenuItem value=''>全部访问方式</MenuItem>
            {Object.entries(SHARE_LINK_ACCESS).map(([k, v]) => (
              <MenuItem key={k} value={k}>
                {v}
              </MenuItem>
            ))}
          </Select>
          <Select
            size='small'
            displayEmpty
            value={
              filters.creator_access === 'lost' ? LOST : filters.creator_id
            }
            onChange={e =>
              setFilter(
                e.target.value === LOST
                  ? { creator_id: '', creator_access: 'lost' }
                  : { creator_id: e.target.value, creator_access: '' },
              )
            }
            inputProps={{ 'aria-label': '创建人' }}
            sx={{ minWidth: 120 }}
          >
            <MenuItem value=''>全部创建人</MenuItem>
            <MenuItem value={LOST}>{CREATOR_LOST}</MenuItem>
            {(list?.creators || []).map(c => (
              <MenuItem key={c.id} value={c.id}>
                {c.name}
              </MenuItem>
            ))}
          </Select>
          <Select
            size='small'
            displayEmpty
            value={filters.partial}
            onChange={e =>
              setFilter({ partial: e.target.value as Filters['partial'] })
            }
            inputProps={{ 'aria-label': '分享范围' }}
            sx={{ minWidth: 150 }}
          >
            <MenuItem value=''>全部范围</MenuItem>
            <MenuItem value='yes'>{PARTIAL_SHORT}</MenuItem>
            <MenuItem value='no'>不含部分开放内容</MenuItem>
          </Select>
          <Select
            size='small'
            value={`${filters.sort}:${filters.order}`}
            onChange={e => {
              const [sort, order] = e.target.value.split(':');
              setFilter({
                sort: sort as Filters['sort'],
                order: order as Filters['order'],
              });
            }}
            inputProps={{ 'aria-label': '排序' }}
            sx={{ minWidth: 150 }}
          >
            <MenuItem value='created_at:desc'>最新创建</MenuItem>
            <MenuItem value='created_at:asc'>最早创建</MenuItem>
            <MenuItem value='expires_at:asc'>最先到期</MenuItem>
            <MenuItem value='expires_at:desc'>最晚到期</MenuItem>
            <MenuItem value='visit_count:desc'>访问最多</MenuItem>
            <MenuItem value='visit_count:asc'>访问最少</MenuItem>
          </Select>
          {nodeId && (
            <Chip
              label={`只看：${list?.data?.[0]?.node_name || '这篇文档'}`}
              onDelete={() => setNodeId('')}
            />
          )}
          <Box sx={{ flex: 1 }} />
          {one && (
            <Button size='small' onClick={() => setRecords({ link: null })}>
              操作记录
            </Button>
          )}
        </Stack>
        {selected.length > 0 && (
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={1}
            sx={{ px: 3, pb: 1, fontSize: 14 }}
          >
            已选 {selected.length} 条
            <Button
              size='small'
              color='error'
              onClick={() => disable(selectedLinks)}
            >
              批量停用
            </Button>
            <Button size='small' onClick={() => setSelected([])}>
              取消选择
            </Button>
          </Stack>
        )}
        <Table
          columns={columns}
          dataSource={list?.data || []}
          rowKey='id'
          size='small'
          sx={{
            ...tableSx,
            // narrow windows scroll sideways instead of squeezing the columns
            '.MuiTableContainer-root': { overflowX: 'auto' },
            // fits 1440-wide windows without scrolling
            '.MuiTable-root': { minWidth: 1100 },
          }}
          rowSelection={{
            selectedRowKeys: selected,
            onChange: keys => {
              // links that can be disabled, of one knowledge base at a time
              const rows = (list?.data || []).filter(
                it => keys.includes(it.id) && it.can_manage && !it.disabled_at,
              );
              const kb = rows[0]?.kb_id;
              setSelected(rows.filter(it => it.kb_id === kb).map(it => it.id));
            },
          }}
          pagination={{
            total: list?.total || 0,
            page: filters.page,
            pageSize: filters.per_page,
            onChange: (page, per_page) =>
              setFilters(f => ({ ...f, page, per_page })),
          }}
          PaginationProps={{
            sx: { borderTop: '1px solid', borderColor: 'divider', p: 2 },
          }}
          renderEmpty={
            loading ? (
              <Box />
            ) : (
              <Stack alignItems={'center'} sx={{ py: 6 }}>
                <img src={NoData} width={140} />
                <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
                  暂无分享链接
                </Box>
              </Stack>
            )
          }
        />
      </Card>

      <Menu
        anchorEl={menu?.el}
        open={!!menu}
        onClose={() => setMenu(null)}
        // opens to the left: the last column is next to the edge
        anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
        transformOrigin={{ vertical: 'top', horizontal: 'right' }}
      >
        {menu?.copy
          ? [
              <MenuItem
                key='both'
                onClick={() => {
                  copy(menu.link, true);
                  setMenu(null);
                }}
              >
                复制链接和密码
              </MenuItem>,
              <MenuItem
                key='link'
                onClick={() => {
                  copy(menu.link, false);
                  setMenu(null);
                }}
              >
                只复制链接
              </MenuItem>,
            ]
          : menu && [
              !menu.link.disabled_at ? (
                <MenuItem
                  key='disable'
                  onClick={() => {
                    disable([menu.link]);
                    setMenu(null);
                  }}
                >
                  停用
                </MenuItem>
              ) : menu.link.can_change ? (
                <MenuItem
                  key='enable'
                  onClick={() => {
                    enable(menu.link);
                    setMenu(null);
                  }}
                >
                  恢复
                </MenuItem>
              ) : null,
              <MenuItem
                key='delete'
                sx={{ color: 'error.main' }}
                onClick={() => {
                  remove(menu.link);
                  setMenu(null);
                }}
              >
                删除
              </MenuItem>,
            ]}
      </Menu>

      {editing && (
        <ShareLinkDialog
          open
          kbId={editing.kb_id}
          site=''
          link={editing}
          onClose={() => setEditing(null)}
          onDone={load}
        />
      )}
      <ShareLinkRecords
        open={!!records}
        onClose={() => setRecords(null)}
        kbId={records?.link?.kb_id || one}
        link={records?.link}
      />
    </Stack>
  );
};

export default ShareLinks;
