import {
  Box,
  Tooltip,
  Stack,
  Select,
  MenuItem,
  Radio,
  RadioGroup,
  FormControlLabel,
  TextField,
} from '@mui/material';
import { getApiV1UserList } from '@/request/User';
import { postApiV1KnowledgeBaseUserInvite } from '@/request/KnowledgeBase';
import {
  getKBWecomMemberLookup,
  getWecomLoginConfig,
  postKBWecomMemberInvite,
  WecomMember,
} from '@/request/wecom';
import { wecomAddedText, wecomMemberShown } from '@/utils/wecomMember';
import {
  ConstsUserKBPermission,
  ConstsUserRole,
  V1KBUserInviteReq,
  V1UserListItemResp,
} from '@/request/types';
import { FormItem } from '@/components/Form';
import NoData from '@/assets/images/nodata.png';
import Card from '@/components/Card';
import { message, Modal, Table } from '@ctzhian/ui';
import dayjs from 'dayjs';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import { useEffect, useState } from 'react';
import { useAppSelector } from '@/store';
import { useFeatureValueSupported } from '@/hooks';
import { VersionCanUse } from '@/components/VersionMask';
import { PROFESSION_VERSION_PERMISSION } from '@/constant/version';

interface AddRoleProps {
  open: boolean;
  onCancel: () => void;
  onOk: () => void;
  selectedIds: string[];
}

// "企业微信成员": the member's WeCom userid, which the login page shows to a
// member who signed in before being added; "已有账号": the account list,
// which only system administrators can read
type AddMode = 'wecom' | 'account';

const AddRole = ({ open, onCancel, onOk, selectedIds }: AddRoleProps) => {
  const { kb_id, user } = useAppSelector(state => state.config);
  const isAdmin = user.role === ConstsUserRole.UserRoleAdmin;
  const [wecomEnabled, setWecomEnabled] = useState(false);
  const [mode, setMode] = useState<AddMode>('account');
  const [wecomUserId, setWecomUserId] = useState('');
  // the member as WeCom names them, looked up before adding: the userid may
  // come from a link anyone can forge, so whoever adds checks the name first
  const [wecomMember, setWecomMember] = useState<WecomMember | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [list, setList] = useState<V1UserListItemResp[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedRowKeys, setSelectedRowKeys] = useState<string>('');
  // default to document management: full control (managing members and
  // settings) has to be chosen deliberately
  const [perm, setPerm] = useState<V1KBUserInviteReq['perm']>(
    ConstsUserKBPermission.UserKBPermissionDocManage,
  );

  const columns: ColumnType<V1UserListItemResp>[] = [
    {
      title: '',
      dataIndex: 'id',
      width: 80,
      render: (text: string) => (
        <Tooltip
          arrow
          placement='top'
          title={selectedIds.includes(text) ? '已添加' : ''}
        >
          <span>
            <Radio
              disableRipple
              size='small'
              disabled={selectedIds.includes(text)}
              checked={selectedRowKeys === text}
              onChange={() => {
                setSelectedRowKeys(text);
              }}
              sx={{
                '.MuiTouchRipple-root': {
                  display: 'none',
                },
              }}
            />
          </span>
        </Tooltip>
      ),
    },
    {
      title: '用户名',
      dataIndex: 'account',
      render: (text: string) => (
        <Stack direction={'row'} alignItems={'center'} gap={2}>
          {text}
        </Stack>
      ),
    },
    {
      title: '上次使用时间',
      dataIndex: 'last_access',
      render: (text: string) => (
        <Box>{text ? dayjs(text).format('YYYY-MM-DD HH:mm:ss') : '-'}</Box>
      ),
    },
  ];
  const getData = () => {
    setLoading(true);
    getApiV1UserList()
      .then(res => {
        setList(res.users || []);
      })
      .finally(() => {
        setLoading(false);
      });
  };

  const onSubmit = () => {
    if (mode === 'wecom') {
      const id = wecomUserId.trim();
      if (!id) {
        message.error('请填写企业微信账号');
        return;
      }
      setSubmitting(true);
      if (!wecomMemberShown(id, wecomMember)) {
        getKBWecomMemberLookup({ kb_id, wecom_userid: id })
          .then(setWecomMember)
          .finally(() => setSubmitting(false));
        return;
      }
      postKBWecomMemberInvite({
        kb_id,
        wecom_userid: wecomMember.wecom_userid,
        perm,
      })
        .then(res => {
          onOk();
          message.success(wecomAddedText(res));
        })
        .finally(() => setSubmitting(false));
      return;
    }
    if (!selectedRowKeys) {
      message.error('请选择用户');
      return;
    }
    postApiV1KnowledgeBaseUserInvite({
      kb_id,
      user_id: selectedRowKeys,
      perm,
    }).then(() => {
      onOk();
      message.success('添加成功');
    });
  };

  useEffect(() => {
    if (open) {
      if (isAdmin) getData();
      getWecomLoginConfig()
        .then(res => {
          const enabled = !!res?.admin_enabled;
          setWecomEnabled(enabled);
          if (enabled) setMode('wecom');
        })
        .catch(() => setWecomEnabled(false));
    } else {
      setSelectedRowKeys('');
      setWecomUserId('');
      setWecomMember(null);
      setMode('account');
      setPerm(
        ConstsUserKBPermission.UserKBPermissionDocManage as V1KBUserInviteReq['perm'],
      );
    }
  }, [open, isAdmin]);

  // three member permissions: implemented by this repository (see
  // IMPLEMENTED_FEATURES), not tied to the license edition
  const isPro = useFeatureValueSupported('adminPermissionControl');

  return (
    <Modal
      title='添加 Wiki 站管理员'
      open={open}
      onCancel={onCancel}
      onOk={onSubmit}
      okText={
        mode === 'wecom' ? (wecomMember ? '确认添加' : '查询姓名') : undefined
      }
      okButtonProps={{ loading: submitting }}
      width={800}
    >
      {isAdmin && wecomEnabled && (
        <RadioGroup
          row
          value={mode}
          onChange={e => setMode(e.target.value as AddMode)}
          sx={{ mb: 2 }}
        >
          <FormControlLabel
            value='wecom'
            control={<Radio size='small' />}
            label='企业微信成员'
          />
          <FormControlLabel
            value='account'
            control={<Radio size='small' />}
            label='已有账号'
          />
        </RadioGroup>
      )}
      {mode === 'wecom' && (
        <FormItem label='企业微信账号'>
          <TextField
            fullWidth
            autoFocus
            value={wecomUserId}
            onChange={e => {
              setWecomUserId(e.target.value);
              setWecomMember(null);
            }}
            placeholder='例如 zhangsan'
          />
          {wecomMember && (
            <Box sx={{ fontSize: 14, mt: 1.5 }}>
              企业微信里的姓名：
              <b>
                {wecomMember.name}（{wecomMember.wecom_userid}）
              </b>
              。确认是这个人后，点「确认添加」。
            </Box>
          )}
          <Box
            sx={{
              fontSize: 12,
              lineHeight: '20px',
              color: 'text.secondary',
              mt: wecomMember ? 2 : 1,
            }}
          >
            即企业微信通讯录里的“账号”。对方用企业微信登录后台被拒时，页面上会显示这个账号，让对方发给你即可。添加后对方以普通用户身份登录，只能看到被添加的知识库。
          </Box>
        </FormItem>
      )}
      {mode === 'account' && !isAdmin && (
        <Box sx={{ fontSize: 14, color: 'text.secondary', py: 2 }}>
          企业微信登录未开启，请联系系统管理员添加成员。
        </Box>
      )}
      {mode === 'account' && isAdmin && (
        <Card
          sx={{
            py: 2,
            border: '1px solid',
            borderColor: 'divider',
          }}
        >
          <Table
            columns={columns}
            dataSource={list}
            rowKey='id'
            size='small'
            updateScrollTop={false}
            sx={{
              '.MuiTableContainer-root': {
                maxHeight: 'calc(100vh - 370px)',
                minHeight: 200,
              },
              '& .MuiTableCell-root': {
                height: 40,
                '&:first-of-type': {
                  pl: 2,
                },
              },
              '.MuiTableHead-root .cx-selection-column .MuiCheckbox-root': {
                visibility: 'hidden',
              },
            }}
            pagination={false}
            // rowSelection={{
            //   hideSelectAll: true,
            //   selectedRowKeys: selectedRowKeys,
            //   getCheckboxProps: (record: V1UserListItemResp) => {
            //     return {
            //       disabled:
            //         selectedRowKeys.length > 0
            //           ? !selectedRowKeys.includes(record.id!)
            //           : false,
            //     };
            //   },
            //   // @ts-expect-error 类型错误
            //   onChange: (selectedRowKeys: string[]) => {
            //     setSelectedRowKeys(selectedRowKeys);
            //   },
            // }}
            renderEmpty={
              loading ? (
                <Box></Box>
              ) : (
                <Stack alignItems={'center'}>
                  <img src={NoData} width={150} />
                  <Box
                    sx={{
                      fontSize: 12,
                      lineHeight: '20px',
                      color: 'text.tertiary',
                    }}
                  >
                    暂无数据
                  </Box>
                </Stack>
              )
            }
          />
        </Card>
      )}
      <FormItem
        label={
          <Stack
            sx={{ display: 'inline-flex' }}
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
          >
            权限
          </Stack>
        }
        sx={{ mt: 2 }}
      >
        <Select
          fullWidth
          sx={{ height: 52 }}
          value={perm}
          MenuProps={{
            sx: {
              '.Mui-disabled': {
                opacity: '1 !important',
                color: 'text.disabled',
              },
            },
          }}
          onChange={e => setPerm(e.target.value as V1KBUserInviteReq['perm'])}
        >
          <MenuItem value={ConstsUserKBPermission.UserKBPermissionFullControl}>
            完全控制
          </MenuItem>

          <MenuItem
            value={ConstsUserKBPermission.UserKBPermissionDocManage}
            disabled={!isPro}
          >
            文档管理{' '}
            {!isPro && (
              <VersionCanUse permission={PROFESSION_VERSION_PERMISSION} />
            )}
          </MenuItem>
          <MenuItem
            value={ConstsUserKBPermission.UserKBPermissionDataOperate}
            disabled={!isPro}
          >
            数据运营{' '}
            {!isPro && (
              <VersionCanUse permission={PROFESSION_VERSION_PERMISSION} />
            )}
          </MenuItem>
        </Select>
      </FormItem>
    </Modal>
  );
};

export default AddRole;
