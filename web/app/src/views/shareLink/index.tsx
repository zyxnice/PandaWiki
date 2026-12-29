'use client';

// 对外分享页（/s#<标识>）：外部人员不用登录，只看到分享的目录或文档。没有问答、
// 搜索、评论、投稿、编辑入口，也没有站点的其他栏目、导航和成员信息。规则见
// docs/adr/ADR-0002-external-share-links.md。
import SourceFallback from '@/components/sourceFallback';
import { useBasePath } from '@/hooks/useBasePath';
import { useStore } from '@/provider';
import {
  getShareLinkNode,
  openShareLink,
  verifyShareLink,
  type ShareLinkFailure,
  type ShareLinkNode,
  type ShareLinkOpen,
} from '@/request/sharedLink';
import {
  firstShareDoc,
  linkedNodeId,
  readShareToken,
  SHARE_LINK_CODES,
  shareDocHref,
  shareLinkProblem,
  shareTreeIds,
  shareTreePath,
  type ShareLinkProblem,
  type ShareTreeNode,
} from '@/utils/shareLink';
import { Editor, useTiptap } from '@ctzhian/tiptap';
import { message } from '@ctzhian/ui';
import {
  Box,
  Button,
  CircularProgress,
  Collapse,
  Drawer,
  IconButton,
  Stack,
  TextField,
  Typography,
} from '@mui/material';
import { readerPage } from '@panda-wiki/ui/contributeCheck';
import dayjs from 'dayjs';
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type MouseEvent,
} from 'react';

type Phase = 'loading' | 'password' | 'ready' | 'problem';

const failureCode = (err: unknown) => Number((err as ShareLinkFailure)?.code);

// 这几种错误说明整条链接现在不能用，换到错误页；其余只影响当前这篇
const LINK_ENDED = [
  SHARE_LINK_CODES.notFound,
  SHARE_LINK_CODES.expired,
  SHARE_LINK_CODES.disabled,
  SHARE_LINK_CODES.unavailable,
] as number[];

const CATALOG_WIDTH = 280;

const Problem = ({ problem }: { problem: ShareLinkProblem }) => (
  <Stack
    alignItems='center'
    justifyContent='center'
    sx={{ minHeight: '60vh', px: 3, textAlign: 'center' }}
    data-testid='share-problem'
  >
    <Typography variant='h6' sx={{ fontWeight: 600, mb: 1 }}>
      {problem.title}
    </Typography>
    <Typography variant='body2' color='text.secondary'>
      {problem.desc}
    </Typography>
  </Stack>
);

const PasswordForm = ({ onSubmit }: { onSubmit: (pw: string) => void }) => {
  const [password, setPassword] = useState('');
  return (
    <Stack
      component='form'
      alignItems='center'
      justifyContent='center'
      sx={{ minHeight: '60vh', px: 3 }}
      onSubmit={e => {
        e.preventDefault();
        if (password) onSubmit(password);
      }}
    >
      <Typography variant='h6' sx={{ fontWeight: 600, mb: 1 }}>
        请输入查看密码
      </Typography>
      <Typography variant='body2' color='text.secondary' sx={{ mb: 3 }}>
        这是一个需要密码的分享链接，密码请向分享人获取
      </Typography>
      <Stack direction='row' gap={1} sx={{ width: '100%', maxWidth: 360 }}>
        <TextField
          size='small'
          type='password'
          autoFocus
          fullWidth
          autoComplete='off'
          placeholder='查看密码'
          value={password}
          onChange={e => setPassword(e.target.value)}
          inputProps={{ maxLength: 128, 'aria-label': '查看密码' }}
        />
        <Button type='submit' variant='contained' disabled={!password}>
          查看
        </Button>
      </Stack>
    </Stack>
  );
};

const TreeItems = ({
  nodes,
  depth,
  current,
  open,
  onToggle,
  onSelect,
}: {
  nodes: ShareTreeNode[];
  depth: number;
  current: string;
  open: Set<string>;
  onToggle: (id: string) => void;
  onSelect: (id: string) => void;
}) => (
  <>
    {nodes.map(n => {
      const folder = n.type === 1;
      const expanded = open.has(n.id);
      return (
        <Box key={n.id}>
          <Box
            role='treeitem'
            aria-expanded={folder ? expanded : undefined}
            aria-selected={n.id === current}
            onClick={() => (folder ? onToggle(n.id) : onSelect(n.id))}
            sx={{
              display: 'flex',
              alignItems: 'center',
              gap: 0.5,
              pl: 1 + depth * 2,
              pr: 1,
              py: 0.75,
              borderRadius: 1,
              cursor: 'pointer',
              fontSize: 14,
              lineHeight: '20px',
              color: n.id === current ? 'primary.main' : 'text.primary',
              fontWeight: n.id === current ? 600 : 400,
              bgcolor: n.id === current ? 'action.selected' : 'transparent',
              '&:hover': { bgcolor: 'action.hover' },
            }}
          >
            <Box
              component='span'
              sx={{ width: 14, flexShrink: 0, color: 'text.secondary' }}
            >
              {folder ? (expanded ? '▾' : '▸') : ''}
            </Box>
            {n.emoji && <span>{n.emoji}</span>}
            <Box
              component='span'
              sx={{
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {n.name}
            </Box>
          </Box>
          {folder && (
            <Collapse in={expanded} unmountOnExit>
              <TreeItems
                nodes={n.children || []}
                depth={depth + 1}
                current={current}
                open={open}
                onToggle={onToggle}
                onSelect={onSelect}
              />
            </Collapse>
          )}
        </Box>
      );
    })}
  </>
);

const ShareDoc = ({
  node,
  onLink,
}: {
  node: ShareLinkNode;
  onLink: (e: MouseEvent<HTMLDivElement>) => void;
}) => {
  const baseUrl = useBasePath();
  const isMarkdown = node.content_type === 'md';
  const editorRef = useTiptap({
    ...readerPage(isMarkdown),
    content: node.content || '',
    immediatelyRender: false,
    baseUrl,
  });
  useEffect(() => {
    if (!editorRef.editor) return;
    editorRef.setContent(node.content || '', isMarkdown ? 'markdown' : 'html');
  }, [editorRef.editor, isMarkdown, node]);

  return (
    <Box>
      <Typography
        component='h1'
        sx={{ fontSize: 30, fontWeight: 700, lineHeight: 1.4, mb: 1 }}
      >
        {node.emoji ? `${node.emoji} ` : ''}
        {node.name}
      </Typography>
      <Typography variant='caption' color='text.secondary'>
        更新于 {dayjs(node.updated_at).format('YYYY-MM-DD HH:mm')}
      </Typography>
      {node.summary && (
        <Box
          data-copy-protected=''
          sx={{
            my: 3,
            p: 2,
            border: '1px solid',
            borderColor: 'divider',
            borderRadius: '10px',
            fontSize: 14,
            lineHeight: '26px',
          }}
        >
          {node.summary}
        </Box>
      )}
      <Box
        className='editor-container'
        data-copy-protected=''
        onClickCapture={onLink}
        sx={{ mt: 3, '.tableWrapper': { overflowX: 'auto', maxWidth: '100%' } }}
      >
        {editorRef.editor ? (
          <Editor editor={editorRef.editor} />
        ) : (
          <CircularProgress size={20} />
        )}
      </Box>
    </Box>
  );
};

const ShareLinkView = () => {
  const { mobile } = useStore();
  const basePath = useBasePath();
  const [token, setToken] = useState<string | null>(null);
  const [phase, setPhase] = useState<Phase>('loading');
  const [problem, setProblem] = useState<ShareLinkProblem>();
  const [info, setInfo] = useState<ShareLinkOpen>();
  const [docId, setDocId] = useState('');
  // 最近取到的一篇（或取不到的原因）；换文档时先留着上一篇，取到再换
  const [loaded, setLoaded] = useState<{
    id: string;
    node?: ShareLinkNode;
    problem?: ShareLinkProblem;
  }>();
  // 访客手动展开、收起过的目录；没动过的目录在当前文档所在路径上就展开
  const [toggled, setToggled] = useState<Map<string, boolean>>(new Map());
  const [drawer, setDrawer] = useState(false);
  const [verifying, setVerifying] = useState(false);

  const isFolder = info?.root_type === 1;
  const inScope = useMemo(() => {
    const ids = shareTreeIds(info?.tree);
    if (info?.root_id) ids.add(info.root_id);
    return ids;
  }, [info]);

  const fail = useCallback((err: unknown) => {
    const code = failureCode(err);
    if (code === SHARE_LINK_CODES.needPassword) {
      setPhase('password');
      return;
    }
    setProblem(shareLinkProblem(code));
    setPhase('problem');
  }, []);

  // 标识和当前文档都从地址里读：# 后面是标识，?doc= 是文档
  useEffect(() => {
    const read = () => {
      setToken(readShareToken(window.location.hash));
      setDocId(new URLSearchParams(window.location.search).get('doc') || '');
    };
    read();
    window.addEventListener('hashchange', read);
    window.addEventListener('popstate', read);
    return () => {
      window.removeEventListener('hashchange', read);
      window.removeEventListener('popstate', read);
    };
  }, []);

  const open = useCallback(
    () =>
      openShareLink(token || '')
        .then(res => {
          if (res?.need_password) {
            setPhase('password');
            return;
          }
          setInfo(res);
          setPhase('ready');
        })
        .catch(fail),
    [token, fail],
  );

  useEffect(() => {
    // 地址里没有像样的标识时不发请求，直接显示链接不存在（见下面的渲染）
    if (token) open();
  }, [token, open]);

  const submitPassword = async (password: string) => {
    if (!token || verifying) return;
    setVerifying(true);
    try {
      await verifyShareLink(token, password);
      await open();
    } catch (err) {
      const code = failureCode(err);
      if (code === SHARE_LINK_CODES.wrongPassword) {
        message.error('密码错误');
      } else if (
        code === SHARE_LINK_CODES.tooMany ||
        (err as ShareLinkFailure)?.status === 429
      ) {
        message.error(
          (err as ShareLinkFailure)?.message || '密码输错次数过多，请稍后再试',
        );
      } else if (LINK_ENDED.includes(code)) {
        fail(err);
      } else {
        message.error('暂时无法验证，请稍后再试');
      }
    } finally {
      setVerifying(false);
    }
  };

  // 要显示的文档：地址里指定的，否则分享的文档本身或目录下的第一篇
  const shownId = useMemo(() => {
    if (!info?.root_id) return '';
    if (docId) return docId;
    if (!isFolder) return info.root_id;
    return firstShareDoc(info.tree)?.id || info.root_id;
  }, [info, docId, isFolder]);

  useEffect(() => {
    if (phase !== 'ready' || !token || !shownId) return;
    let current = true;
    getShareLinkNode(token, shownId)
      .then(res => {
        if (current) setLoaded({ id: shownId, node: res });
      })
      .catch(err => {
        if (!current) return;
        const code = failureCode(err);
        if (
          code === SHARE_LINK_CODES.needPassword ||
          LINK_ENDED.includes(code)
        ) {
          fail(err);
          return;
        }
        setLoaded({ id: shownId, problem: shareLinkProblem(code) });
      });
    return () => {
      current = false;
    };
  }, [phase, token, shownId, fail]);
  const nodeLoading = loaded?.id !== shownId;
  const node = loaded?.node;
  const nodeProblem = nodeLoading ? undefined : loaded?.problem;

  // 展开的目录：手动展开、收起过的按访客的，其余在当前文档所在路径上的展开
  const openFolders = useMemo(() => {
    const path = new Set(shareTreePath(info?.tree, shownId).slice(0, -1));
    const out = new Set<string>();
    for (const id of shareTreeIds(info?.tree))
      if (toggled.get(id) ?? path.has(id)) out.add(id);
    return out;
  }, [info, shownId, toggled]);

  const select = useCallback(
    (id: string) => {
      if (!token) return;
      window.history.pushState(
        null,
        '',
        shareDocHref(
          window.location.pathname,
          id === info?.root_id ? '' : id,
          token,
        ),
      );
      setDocId(id === info?.root_id ? '' : id);
      // 新文档所在的目录重新跟着展开
      setToggled(prev => {
        const next = new Map(prev);
        shareTreePath(info?.tree, id).forEach(f => next.delete(f));
        return next;
      });
      setDrawer(false);
      document.querySelector('#share-scroll')?.scrollTo({ top: 0 });
    },
    [token, info],
  );

  const toggle = useCallback(
    (id: string) =>
      setToggled(prev => new Map(prev).set(id, !openFolders.has(id))),
    [openFolders],
  );

  // 正文里指向本站文档的链接：分享范围内的在这里打开，范围外的不跳到登录页
  const onLink = useCallback(
    (e: MouseEvent<HTMLDivElement>) => {
      const a = (e.target as HTMLElement).closest('a');
      if (!a) return;
      const id = linkedNodeId(
        a.getAttribute('href'),
        window.location.origin,
        basePath,
      );
      if (!id) return;
      e.preventDefault();
      e.stopPropagation();
      if (inScope.has(id)) select(id);
      else message.warning('这篇文档不在分享范围内');
    },
    [basePath, inScope, select],
  );

  if (token === '')
    return <Problem problem={shareLinkProblem(SHARE_LINK_CODES.notFound)} />;
  if (phase === 'loading' || token === null) {
    return (
      <Stack
        alignItems='center'
        justifyContent='center'
        sx={{ height: '60vh' }}
      >
        <CircularProgress size={28} />
      </Stack>
    );
  }
  if (phase === 'problem' && problem) return <Problem problem={problem} />;
  if (phase === 'password') {
    return (
      <Box sx={{ opacity: verifying ? 0.6 : 1 }}>
        <PasswordForm onSubmit={submitPassword} />
      </Box>
    );
  }

  const tree = isFolder && (
    <Box role='tree' sx={{ p: 1 }}>
      <Box
        role='treeitem'
        aria-selected={shownId === info?.root_id}
        onClick={() => info?.root_id && select(info.root_id)}
        sx={{
          px: 1,
          py: 1,
          fontWeight: 600,
          fontSize: 15,
          cursor: 'pointer',
          borderBottom: '1px solid',
          borderColor: 'divider',
          mb: 1,
        }}
      >
        {info?.name}
      </Box>
      {info?.tree?.length ? (
        <TreeItems
          nodes={info.tree}
          depth={0}
          current={shownId}
          open={openFolders}
          onToggle={toggle}
          onSelect={select}
        />
      ) : (
        <Typography variant='body2' color='text.secondary' sx={{ px: 1 }}>
          目录下还没有对外可见的文档
        </Typography>
      )}
    </Box>
  );

  const expiry = info?.expires_at
    ? `有效期至 ${dayjs(info.expires_at).format('YYYY-MM-DD HH:mm')}`
    : '长期有效';

  return (
    <Box sx={{ height: '100vh', display: 'flex', flexDirection: 'column' }}>
      <Stack
        direction='row'
        alignItems='center'
        gap={1}
        sx={{
          height: 56,
          px: 2,
          flexShrink: 0,
          borderBottom: '1px solid',
          borderColor: 'divider',
        }}
      >
        {isFolder && mobile && (
          <IconButton
            aria-label='目录'
            size='small'
            onClick={() => setDrawer(true)}
          >
            ☰
          </IconButton>
        )}
        <Typography
          sx={{
            fontWeight: 600,
            flex: 1,
            minWidth: 0,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
          }}
        >
          {info?.name}
        </Typography>
        <Typography variant='caption' color='text.secondary' noWrap>
          {expiry}
        </Typography>
      </Stack>
      <Box sx={{ flex: 1, display: 'flex', minHeight: 0 }}>
        {isFolder && !mobile && (
          <Box
            component='nav'
            aria-label='分享的目录'
            sx={{
              width: CATALOG_WIDTH,
              flexShrink: 0,
              overflowY: 'auto',
              borderRight: '1px solid',
              borderColor: 'divider',
            }}
          >
            {tree}
          </Box>
        )}
        {isFolder && mobile && (
          <Drawer open={drawer} onClose={() => setDrawer(false)}>
            <Box sx={{ width: '80vw', maxWidth: CATALOG_WIDTH }}>{tree}</Box>
          </Drawer>
        )}
        <Box id='share-scroll' sx={{ flex: 1, overflowY: 'auto', minWidth: 0 }}>
          <Box
            sx={{ maxWidth: 860, mx: 'auto', px: mobile ? 2 : 5, py: 4 }}
            data-testid='share-content'
          >
            {nodeProblem ? (
              <Problem problem={nodeProblem} />
            ) : nodeLoading && !node ? (
              <CircularProgress size={24} />
            ) : node && node.type === 1 ? (
              <Box>
                <Typography
                  component='h1'
                  sx={{ fontSize: 26, fontWeight: 700, mb: 2 }}
                >
                  {node.name}
                </Typography>
                {node.children?.length ? (
                  node.children.map(c => (
                    <Box
                      key={c.id}
                      onClick={() =>
                        c.type === 1 ? toggle(c.id) : select(c.id)
                      }
                      sx={{
                        py: 1,
                        cursor: 'pointer',
                        borderBottom: '1px solid',
                        borderColor: 'divider',
                        '&:hover': { color: 'primary.main' },
                      }}
                    >
                      {c.type === 1 ? '📁 ' : '📄 '}
                      {c.name}
                    </Box>
                  ))
                ) : (
                  <Typography variant='body2' color='text.secondary'>
                    目录下还没有对外可见的文档
                  </Typography>
                )}
              </Box>
            ) : node ? (
              <SourceFallback
                key={`${node.id}:${node.content}`}
                source={node.content || ''}
                notice='这篇文档含有无法按格式显示的内容，下面按纯文本显示原文'
                copyProtected
              >
                <ShareDoc node={node} onLink={onLink} />
              </SourceFallback>
            ) : null}
          </Box>
        </Box>
      </Box>
    </Box>
  );
};

export default ShareLinkView;
