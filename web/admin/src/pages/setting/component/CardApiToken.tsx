// "API Token": the tokens with which scripts call the admin console's API on
// this knowledge base. A token is shown once, right after it was created;
// the list has only its last characters.
import NoData from '@/assets/images/nodata.png';
import KeyGuide from '@/components/KeyGuide';
import { BUSINESS_VERSION_PERMISSION } from '@/constant/version';
import { useFeatureValueSupported } from '@/hooks';
import { useSubmitOnce } from '@/hooks/useSubmitOnce';
import {
  APITokenItem,
  deleteAPIToken,
  getAPITokens,
  patchAPIToken,
  postAPIToken,
} from '@/request/apiToken';
import { useAppSelector } from '@/store';
import { copyText } from '@/utils';
import {
  API_TOKEN_PERM_LABELS,
  APITokenPermission,
  apiTokenLabel,
  apiTokenReduced,
  checkAPITokenName,
} from '@/utils/apiKeys';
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
  Tooltip,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useRef, useState } from 'react';
import { Form, FormItem, SettingCardItem } from './Common';

const formatTime = (t: string) => dayjs(t).format('YYYY-MM-DD HH:mm');

const columns = (
  onEdit: (t: APITokenItem) => void,
  onDelete: (t: APITokenItem) => void,
): ColumnType<APITokenItem>[] => [
  {
    title: '名称',
    dataIndex: 'name',
    render: (name: string) => <Box sx={{ wordBreak: 'break-all' }}>{name}</Box>,
  },
  {
    title: 'Token',
    dataIndex: 'token_tail',
    width: 150,
    render: (_: string, t: APITokenItem) => (
      <Stack direction={'row'} alignItems={'center'} gap={0.5}>
        <Box component='code' sx={{ fontSize: 12 }}>
          {apiTokenLabel(t)}
        </Box>
        {t.legacy && (
          <Tooltip
            title='旧版本创建，在数据库里没有加密保存。仍可使用，建议创建新的代替后删除。'
            placement='top'
            arrow
          >
            <Chip size='small' label='旧版' variant='outlined' />
          </Tooltip>
        )}
      </Stack>
    ),
  },
  {
    title: '权限',
    dataIndex: 'permission',
    width: 150,
    render: (p: APITokenPermission, t: APITokenItem) => {
      const reduced = apiTokenReduced(t);
      return (
        <>
          {API_TOKEN_PERM_LABELS[p] || p}
          {reduced && (
            <Box sx={{ fontSize: 12, color: 'warning.main' }}>{reduced}</Box>
          )}
        </>
      );
    },
  },
  {
    title: '创建人',
    dataIndex: 'user_account',
    render: (_: string, t: APITokenItem) => (
      <>
        <Box sx={{ wordBreak: 'break-all' }}>
          {t.user_name || t.user_account || '（账号已删除）'}
        </Box>
        <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
          {formatTime(t.created_at)}
        </Box>
      </>
    ),
  },
  {
    title: '最近使用',
    dataIndex: 'last_used_at',
    render: (at: string | null, t: APITokenItem) =>
      at ? (
        <>
          {formatTime(at)}
          <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
            {t.last_used_ip}
          </Box>
        </>
      ) : (
        '从未使用'
      ),
  },
  {
    title: '操作',
    dataIndex: 'id',
    width: 110,
    render: (_: string, t: APITokenItem) => (
      <Stack direction={'row'} gap={1.5}>
        <Button
          size='small'
          sx={{ minWidth: 0, p: 0 }}
          onClick={() => onEdit(t)}
        >
          修改
        </Button>
        <Button
          size='small'
          color='error'
          sx={{ minWidth: 0, p: 0 }}
          onClick={() => onDelete(t)}
        >
          删除
        </Button>
      </Stack>
    ),
  },
];

type TokenForm = { id: string; name: string; permission: APITokenPermission };

// the least permission is preselected
const newToken: TokenForm = { id: '', name: '', permission: 'data_operate' };

const CardApiToken = () => {
  const { kb_id } = useAppSelector(state => state.config);
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('apiCall');
  const [list, setList] = useState<APITokenItem[]>([]);
  // the token being created (no id) or changed
  const [form, setForm] = useState<TokenForm>(newToken);
  const [formOpen, setFormOpen] = useState(false);
  const [created, setCreated] = useState('');

  // an answer for the knowledge base left meanwhile is dropped
  const current = useRef(kb_id);
  const load = () => {
    if (!enabled || !kb_id) return;
    getAPITokens({ kb_id }).then(res => {
      if (current.current === kb_id) setList(res || []);
    });
  };
  useEffect(() => {
    current.current = kb_id;
    setList([]);
    setFormOpen(false);
    setCreated('');
    load();
  }, [kb_id, enabled]);

  const openForm = (f: TokenForm) => {
    setForm(f);
    setFormOpen(true);
  };

  const submit = async () => {
    const name = checkAPITokenName(form.name);
    if (!name.ok) {
      message.error(name.error);
      return;
    }
    const { id, permission } = form;
    if (id) {
      await patchAPIToken({ kb_id, id, name: name.name, permission });
      message.success('修改成功');
    } else {
      const res = await postAPIToken({ kb_id, name: name.name, permission });
      setCreated(res.token);
    }
    setFormOpen(false);
    load();
  };
  const [submitting, onSubmit] = useSubmitOnce(submit, formOpen);

  const remove = (t: APITokenItem) => {
    Modal.confirm({
      title: '删除 API Token',
      content: `删除后「${t.name}」立即失效，使用它的程序需要换新的 Token。确定删除吗？`,
      okText: '删除',
      okButtonProps: { color: 'error' },
      onOk: () =>
        deleteAPIToken({ kb_id, id: t.id }).then(() => {
          message.success('删除成功');
          load();
        }),
    });
  };

  return (
    <SettingCardItem
      title='API Token'
      permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
      extra={
        <Button
          color='primary'
          size='small'
          onClick={() => openForm(newToken)}
          sx={{ textTransform: 'none' }}
        >
          创建 API Token
        </Button>
      }
    >
      <KeyGuide current='api' />
      <Box sx={{ fontSize: 12, color: 'text.tertiary', lineHeight: '20px' }}>
        Token
        只对本知识库有效，能做的事不超过创建人当前的权限：创建人被降权时随之降低，被移出知识库或账号被删除时一并删除。用
        Token 不能管理 Token、知识库成员和用户组。修改和删除立即生效。
      </Box>
      <Table
        columns={columns(
          t => openForm({ id: t.id, name: t.name, permission: t.permission }),
          remove,
        )}
        dataSource={list}
        rowKey='id'
        size='small'
        pagination={false}
        updateScrollTop={false}
        renderEmpty={
          <Stack
            alignItems={'center'}
            sx={{ my: 2, fontSize: 14, color: 'text.tertiary' }}
          >
            <img src={NoData} width={104} />
            <Box>还没有 API Token</Box>
          </Stack>
        }
      />

      <Modal
        open={formOpen}
        title={form.id ? '修改 API Token' : '创建 API Token'}
        // closed and opened again, it could be submitted a second time
        onCancel={() => !submitting && setFormOpen(false)}
        cancelButtonProps={{ disabled: submitting }}
        onOk={onSubmit}
        okText={form.id ? '保存' : '创建'}
        okButtonProps={{ loading: submitting }}
      >
        <Form vertical>
          <FormItem label='名称' required>
            <TextField
              fullWidth
              value={form.name}
              placeholder='写明用在哪里，例如：每日同步脚本'
              slotProps={{ htmlInput: { maxLength: 64 } }}
              onChange={e => setForm({ ...form, name: e.target.value })}
            />
          </FormItem>
          <FormItem label='权限' required>
            <Select
              fullWidth
              sx={{ height: 52 }}
              value={form.permission}
              onChange={e =>
                setForm({
                  ...form,
                  permission: e.target.value as APITokenPermission,
                })
              }
            >
              {Object.entries(API_TOKEN_PERM_LABELS).map(([p, label]) => (
                <MenuItem key={p} value={p}>
                  {label}
                </MenuItem>
              ))}
            </Select>
          </FormItem>
          <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
            按最小需要选择：数据运营只能查看统计和问答记录、管理评论；文档管理只能读写和发布文档；完全控制包含以上两者，还可以修改知识库设置。
          </Box>
        </Form>
      </Modal>

      <Modal
        open={!!created}
        title='API Token 已创建'
        onCancel={() => setCreated('')}
        onOk={() => setCreated('')}
        okText='我已保存'
        showCancel={false}
        width={600}
      >
        <Stack gap={2}>
          <Alert severity='warning'>
            Token
            只显示这一次，关闭后无法再查看。请现在复制并妥善保存，不要写进代码仓库或日志。
          </Alert>
          <Stack direction={'row'} gap={1} alignItems={'center'}>
            <TextField
              fullWidth
              size='small'
              value={created}
              slotProps={{
                input: { readOnly: true, sx: { fontFamily: 'monospace' } },
              }}
              onFocus={e => e.target.select()}
            />
            <Button
              variant='contained'
              size='small'
              sx={{ flexShrink: 0 }}
              onClick={() => copyText(created)}
            >
              复制
            </Button>
          </Stack>
          <Box
            sx={{ fontSize: 12, color: 'text.secondary', lineHeight: '20px' }}
          >
            调用后台接口时放在请求头里：Authorization: Bearer &lt;Token&gt;
          </Box>
        </Stack>
      </Modal>
    </SettingCardItem>
  );
};

export default CardApiToken;
