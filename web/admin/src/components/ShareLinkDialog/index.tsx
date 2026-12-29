// Creating a share link for a folder or document (from the document tree or
// the overview), or changing the expiry and access of one. Defaults: 7 days
// and a password the server suggests. A permanent anonymous link needs a
// second confirmation (the backend refuses it without). Content open only to
// some members ("部分开放") goes out only when full control (or a system
// administrator) ticks it: required when the node or a folder above it is
// such content, an option (off) for what a folder holds below. After
// creating, the address and the password are shown with buttons to copy
// them. Rules: docs/adr/ADR-0002-external-share-links.md.
import { FormItem } from '@/components/Form';
import { useSubmitOnce } from '@/hooks/useSubmitOnce';
import {
  CreatedShareLink,
  getShareLinkPreview,
  getShareLinkSetting,
  postShareLink,
  postUpdateShareLink,
  ShareLinkAccess,
  ShareLinkItem,
  ShareLinkPreview,
  ShareLinkSetting,
} from '@/request/shareLinks';
import { copyText } from '@/utils';
import {
  choiceOf,
  ExpiryChoice,
  expiryText,
  expiryToSend,
  SHARE_LINK_PASSWORD_MIN,
  sharePasswordProblem,
  shareLinkCopyText,
  shareLinkUrl,
  SHARE_LINK_DAYS,
  SHARE_LINK_DEFAULT_DAYS,
  PARTIAL_LABEL,
} from '@/utils/shareLinks';
import { message, Modal } from '@ctzhian/ui';
import {
  Alert,
  Box,
  Button,
  Checkbox,
  FormControlLabel,
  MenuItem,
  Radio,
  RadioGroup,
  Select,
  Stack,
  TextField,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';

type Props = {
  open: boolean;
  onClose: () => void;
  kbId: string;
  /** where readers open the site of kbId, '' when unknown */
  site: string;
  /** create a link for this folder or document */
  node?: { id: string; name: string };
  /** or change this link */
  link?: ShareLinkItem;
  /** after a link was created or changed */
  onDone?: () => void;
};

type Choice = 'days' | 'date' | 'permanent';

const Hint = ({ children }: { children: React.ReactNode }) => (
  <Box sx={{ fontSize: 12, color: 'text.tertiary', lineHeight: '20px' }}>
    {children}
  </Box>
);

/** the address (and password) of a new link, to copy */
export const CreatedLink = ({
  link,
  site,
}: {
  link: CreatedShareLink;
  site: string;
}) => {
  const url = site ? shareLinkUrl(site, link.token) : '';
  return (
    <Stack gap={2}>
      {!url && (
        <Alert severity='warning'>
          知识库还没有设置前台访问地址，暂时无法生成完整链接。请先在「设置 -
          前台网站」里填写访问地址，之后可以在「分享」页复制。
        </Alert>
      )}
      {url && (
        <FormItem label='链接'>
          <TextField
            fullWidth
            size='small'
            value={url}
            InputProps={{ readOnly: true, sx: { fontFamily: 'monospace' } }}
            onFocus={e => e.target.select()}
          />
        </FormItem>
      )}
      {link.password && (
        <FormItem label='查看密码'>
          <TextField
            fullWidth
            size='small'
            value={link.password}
            InputProps={{ readOnly: true, sx: { fontFamily: 'monospace' } }}
            onFocus={e => e.target.select()}
          />
        </FormItem>
      )}
      <Hint>
        有效期：{expiryText(link)}。
        {link.password
          ? '把链接和密码一起发给对方，对方打开后输入密码即可查看。'
          : '拿到链接的人不用登录、不用密码就能查看。'}
        以后也可以在「分享」页再次复制、修改或停用。
      </Hint>
      {url && (
        <Stack direction={'row'} gap={1}>
          {link.password && (
            <Button
              variant='contained'
              size='small'
              onClick={() =>
                copyText(shareLinkCopyText(link.node_name, url, link.password))
              }
            >
              复制链接和密码
            </Button>
          )}
          <Button
            variant={link.password ? 'outlined' : 'contained'}
            size='small'
            onClick={() => copyText(shareLinkCopyText(link.node_name, url))}
          >
            复制链接
          </Button>
        </Stack>
      )}
    </Stack>
  );
};

const ShareLinkDialog = ({
  open,
  onClose,
  kbId,
  site,
  node,
  link,
  onDone,
}: Props) => {
  const navigate = useNavigate();
  const editing = !!link;
  const [setting, setSetting] = useState<ShareLinkSetting | null>(null);
  const [preview, setPreview] = useState<ShareLinkPreview | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [choice, setChoice] = useState<Choice>('days');
  const [days, setDays] = useState<number>(SHARE_LINK_DEFAULT_DAYS);
  const [date, setDate] = useState('');
  const [access, setAccess] = useState<ShareLinkAccess>('password');
  const [password, setPassword] = useState('');
  const [created, setCreated] = useState<CreatedShareLink | null>(null);
  // creating: the option below a folder / the confirmation; changing: keep it
  const [includePartial, setIncludePartial] = useState(false);
  const [confirmPartial, setConfirmPartial] = useState(false);

  const nodeId = link?.node_id || node?.id || '';
  const name = link?.node_name || node?.name || '';

  useEffect(() => {
    if (!open) return;
    setCreated(null);
    setLoadFailed(false);
    setPreview(null);
    setSetting(null);
    setConfirmPartial(false);
    setIncludePartial(!!link?.include_partial);
    if (link) {
      const now = choiceOf(link);
      setChoice(now.kind);
      setDate(
        now.kind === 'date'
          ? now.date
          : dayjs().add(SHARE_LINK_DEFAULT_DAYS, 'day').format('YYYY-MM-DD'),
      );
      setDays(SHARE_LINK_DEFAULT_DAYS);
      setAccess(link.access);
      setPassword('');
      return;
    }
    setChoice('days');
    setDays(SHARE_LINK_DEFAULT_DAYS);
    setDate(dayjs().add(SHARE_LINK_DEFAULT_DAYS, 'day').format('YYYY-MM-DD'));
    setAccess('password');
    setPassword('');
    if (!kbId || !nodeId) return;
    Promise.all([
      getShareLinkSetting({ kb_id: kbId }),
      getShareLinkPreview({ kb_id: kbId, node_id: nodeId }),
    ])
      .then(([s, p]) => {
        setSetting(s);
        setPreview(p);
        setPassword(p.suggested_password);
      })
      .catch(() => setLoadFailed(true));
    // a new dialog for each link or node
  }, [open, kbId, nodeId, link]);

  const expiryChoice: ExpiryChoice =
    choice === 'days'
      ? { kind: 'days', days }
      : choice === 'date'
        ? { kind: 'date', date }
        : { kind: 'permanent' };
  // content open only to some members: required for the node itself (or a
  // folder above), an option for what a folder holds below
  const partialRequired = !editing && !!preview?.partial_required;
  const partialOffered =
    !editing &&
    !partialRequired &&
    !!preview?.can_include_partial &&
    preview.type === 1 &&
    preview.partial_visible_docs > preview.visible_docs;
  const withPartial = partialRequired || (partialOffered && includePartial);
  const typedProblem =
    [...password].length >= SHARE_LINK_PASSWORD_MIN
      ? sharePasswordProblem(password)
      : '';
  // a password is needed unless the link keeps the one it has
  const keepsPassword = editing && link.access === 'password' && !password;
  const problem = (() => {
    if (expiryToSend(expiryChoice, link) === '') return '到期日期不能早于今天';
    if (access === 'password' && !keepsPassword)
      return sharePasswordProblem(password);
    return '';
  })();
  const blocked =
    !editing &&
    (!setting ||
      !preview ||
      !setting.available ||
      !setting.enabled ||
      !preview.shareable ||
      (partialRequired && !confirmPartial));

  const send = (confirmOpen: boolean) => {
    const expiry = expiryToSend(expiryChoice, link);
    if (expiry === '') return Promise.reject();
    const pw = access === 'password' ? password : '';
    if (link)
      return postUpdateShareLink({
        kb_id: link.kb_id,
        id: link.id,
        access,
        password: pw,
        confirm_open: confirmOpen,
        // only turned off here; turning it on is a new link
        ...(link.include_partial ? { include_partial: includePartial } : {}),
        // as the form shows it: when someone changed the link since,
        // nothing is saved (the refusal says so) and the list is reloaded
        updated_at: link.updated_at,
        ...expiry,
      }).then(
        () => {
          message.success('已保存');
          onDone?.();
          onClose();
        },
        err => {
          onDone?.();
          throw err;
        },
      );
    return postShareLink({
      kb_id: kbId,
      node_id: nodeId,
      access,
      password: pw,
      confirm_open: confirmOpen,
      include_partial: withPartial,
      // ticked by the caller: the confirmation, or the option itself next to
      // its warning
      confirm_partial: partialRequired ? confirmPartial : withPartial,
      ...expiry,
    }).then(res => {
      setCreated(res);
      onDone?.();
    });
  };

  const submit = () => {
    if (problem) {
      message.error(problem);
      return Promise.resolve();
    }
    if (access === 'anonymous' && choice === 'permanent')
      return new Promise<void>(resolve => {
        Modal.confirm({
          title: editing ? '改成永久匿名链接？' : '创建永久匿名链接？',
          content:
            '任何拿到链接的人都能一直查看，不需要登录和密码，直到你手动停用或删除。确定继续吗？',
          okText: '确定',
          // a refusal was shown by the request client
          onOk: () =>
            send(true)
              .catch(() => undefined)
              .finally(resolve),
          onCancel: () => resolve(),
        });
      });
    return send(false);
  };
  const [submitting, onSubmit] = useSubmitOnce(submit, open && !created);

  if (created)
    return (
      <Modal
        title='分享链接已创建'
        open={open}
        onCancel={onClose}
        onOk={onClose}
        okText='完成'
        showCancel={false}
        width={560}
      >
        <CreatedLink link={created} site={site} />
      </Modal>
    );

  const isFolder = editing ? link.node_type === 1 : preview?.type === 1;

  return (
    <Modal
      title={`${editing ? '修改' : '对外分享'}「${name}」`}
      open={open}
      onCancel={() => !submitting && onClose()}
      onOk={onSubmit}
      okText={editing ? '保存' : '创建链接'}
      okButtonProps={{ loading: submitting, disabled: blocked }}
      width={560}
    >
      <Stack gap={2}>
        {loadFailed && (
          <Alert severity='error'>
            没有读到这篇文档的分享信息，请稍后再试。
          </Alert>
        )}
        {setting && !setting.available && (
          <Alert severity='error'>
            {setting.unavailable ||
              '部署的 JWT_SECRET 不能用于对外分享，请联系部署管理员。'}
          </Alert>
        )}
        {setting?.available && !setting.enabled && (
          <Alert
            severity='warning'
            action={
              setting.can_change ? (
                <Button
                  size='small'
                  onClick={() => {
                    onClose();
                    navigate('/external-share');
                  }}
                >
                  去打开
                </Button>
              ) : undefined
            }
          >
            这个知识库还没有打开「允许对外分享」
            {setting.can_change
              ? '，请先在「分享」页打开。'
              : '，请联系完全控制权限的成员打开。'}
          </Alert>
        )}
        {preview && !preview.shareable && (
          <Alert severity='error'>{preview.reason}</Alert>
        )}
        {partialRequired && preview?.shareable && (
          <Box>
            <Alert severity='warning'>
              这份内容在知识库内只给部分成员看，创建后拿到链接的人都能看到。
              {preview.type === 1
                ? `当前会对外可见 ${preview.partial_visible_docs} 篇文档${
                    preview.partial_excluded_docs > 0
                      ? `，另有 ${preview.partial_excluded_docs} 篇访问范围是「完全禁止」，不会显示`
                      : ''
                  }。`
                : '会对外可见这 1 篇文档。'}
            </Alert>
            <FormControlLabel
              sx={{ ml: -0.5 }}
              control={
                <Checkbox
                  size='small'
                  checked={confirmPartial}
                  onChange={e => setConfirmPartial(e.target.checked)}
                  inputProps={{
                    'aria-label': '确认对外分享只给部分成员看的内容',
                  }}
                />
              }
              label='我已了解，确认对外分享'
            />
          </Box>
        )}
        {!editing && preview?.shareable && (
          <Alert severity='info'>
            {preview.type === 1 ? (
              <>
                目录下当前有{' '}
                {withPartial
                  ? preview.partial_visible_docs
                  : preview.visible_docs}{' '}
                篇文档对外可见
                {(() => {
                  const out = withPartial
                    ? preview.partial_excluded_docs
                    : preview.excluded_docs;
                  if (!out) return '';
                  return withPartial
                    ? `，另有 ${out} 篇访问范围是「完全禁止」，不会显示`
                    : `，另有 ${out} 篇访问范围是「部分开放」或「完全禁止」，不会显示`;
                })()}
                。以后在这个目录下新发布的文档也会包含在内。
                {!withPartial &&
                  !preview.can_include_partial &&
                  preview.partial_visible_docs > preview.visible_docs &&
                  '如需包含只给部分成员看的内容，请联系完全控制权限的成员或系统管理员。'}
              </>
            ) : (
              '对方只能看到这篇文档。'
            )}
            只显示已发布的版本，发布新版本后自动更新，草稿不会对外显示。
          </Alert>
        )}
        {partialOffered && preview && (
          <Box>
            <FormControlLabel
              sx={{ ml: -0.5 }}
              control={
                <Checkbox
                  size='small'
                  checked={includePartial}
                  onChange={e => setIncludePartial(e.target.checked)}
                  inputProps={{ 'aria-label': PARTIAL_LABEL }}
                />
              }
              label={`同时${PARTIAL_LABEL}（${
                preview.partial_visible_docs - preview.visible_docs
              } 篇）`}
            />
            {includePartial && (
              <Alert severity='warning'>
                这 {preview.partial_visible_docs - preview.visible_docs}{' '}
                篇在知识库内只给部分成员看，创建后拿到链接的人都能看到。只对这条链接生效，「完全禁止」的始终不会显示。
              </Alert>
            )}
          </Box>
        )}
        {editing && link.include_partial && (
          <Box>
            <FormControlLabel
              sx={{ ml: -0.5 }}
              control={
                <Checkbox
                  size='small'
                  checked={includePartial}
                  onChange={e => setIncludePartial(e.target.checked)}
                  inputProps={{ 'aria-label': PARTIAL_LABEL }}
                />
              }
              label={PARTIAL_LABEL}
            />
            <Hint>
              {includePartial
                ? '这条链接会对外显示只给部分成员看的内容（「完全禁止」的除外）。'
                : '取消后这些内容不再对外显示；如果分享的目录或文档本身只给部分成员看，链接会失效。已经打开的页面需要重新打开。'}
            </Hint>
          </Box>
        )}
        {editing && (
          <Hint>
            位置：{link.location || '-'}
            {isFolder &&
              (link.status === 'unknown'
                ? '；当前对外可见的文档数暂时查不到'
                : `；当前对外可见 ${link.visible_docs} 篇文档`)}
          </Hint>
        )}

        <FormItem label='有效期'>
          <Stack direction={'row'} gap={1} alignItems={'center'}>
            <Select
              size='small'
              sx={{ minWidth: 140 }}
              value={choice === 'days' ? String(days) : choice}
              onChange={e => {
                const v = e.target.value;
                if (v === 'date' || v === 'permanent') setChoice(v);
                else {
                  setChoice('days');
                  setDays(Number(v));
                }
              }}
              inputProps={{ 'aria-label': '有效期' }}
            >
              {SHARE_LINK_DAYS.map(d => (
                <MenuItem key={d} value={String(d)}>
                  {d} 天
                </MenuItem>
              ))}
              <MenuItem value='date'>自定义日期</MenuItem>
              <MenuItem value='permanent'>永久</MenuItem>
            </Select>
            {choice === 'date' && (
              <TextField
                size='small'
                type='date'
                value={date}
                onChange={e => setDate(e.target.value)}
                inputProps={{
                  'aria-label': '到期日期',
                  min: dayjs().format('YYYY-MM-DD'),
                }}
              />
            )}
          </Stack>
          <Hint>
            {choice === 'permanent'
              ? '不会自动失效，不再需要时请手动停用或删除。'
              : (() => {
                  const e = expiryToSend(expiryChoice, link);
                  return e
                    ? `到 ${dayjs(e.expires_at).format('YYYY-MM-DD HH:mm')} 失效。`
                    : '到期日期不能早于今天。';
                })()}
          </Hint>
        </FormItem>

        <FormItem label='访问方式'>
          <RadioGroup
            row
            value={access}
            onChange={e => setAccess(e.target.value as ShareLinkAccess)}
          >
            <FormControlLabel
              value='password'
              control={<Radio size='small' />}
              label='需要查看密码'
            />
            <FormControlLabel
              value='anonymous'
              control={<Radio size='small' />}
              label='匿名访问（不需要密码）'
            />
          </RadioGroup>
          {access === 'password' && (
            <TextField
              fullWidth
              size='small'
              value={password}
              placeholder={
                editing && link.access === 'password'
                  ? '不修改请留空'
                  : '6 到 32 位'
              }
              onChange={e => setPassword(e.target.value.trim())}
              // too long or a space: said while typing (too short only when
              // saving, not at the first character)
              error={!!typedProblem}
              helperText={typedProblem}
              inputProps={{ 'aria-label': '查看密码' }}
              sx={{ mt: 1 }}
            />
          )}
          <Hint>
            {access === 'password'
              ? editing
                ? '修改密码后，已经打开的页面需要重新输入新密码。'
                : '密码已自动生成，可以修改。连续输错会被暂时限制。'
              : choice === 'permanent'
                ? '永久且匿名：任何拿到链接的人都能一直查看，创建前会再确认一次。'
                : '拿到链接的人不用登录、不用密码就能查看。'}
          </Hint>
        </FormItem>
      </Stack>
    </Modal>
  );
};

export default ShareLinkDialog;
