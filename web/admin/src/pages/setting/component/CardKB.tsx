import {
  deleteApiV1KnowledgeBaseUserDelete,
  getApiV1KnowledgeBaseUserList,
  patchApiV1KnowledgeBaseUserUpdate,
} from '@/request/KnowledgeBase';
import {
  ConstsUserKBPermission,
  V1KBUserListItemResp,
  V1KBUserUpdateReq,
} from '@/request/types';
import { useAppSelector } from '@/store';
import { useFeatureValueSupported } from '@/hooks';
import { setRefreshAdminRequest } from '@/store/slices/config';
import { memberLabel } from '@/utils/wecomMember';
import { Ellipsis, message, Modal } from '@ctzhian/ui';
import { IconIcon_tool_close, IconTianjiachengyuan } from '@panda-wiki/icons';
import InfoIcon from '@mui/icons-material/Info';
import { Box, Button, MenuItem, Select, Stack, Tooltip } from '@mui/material';
import { useEffect, useState } from 'react';
import { useDispatch } from 'react-redux';
import AddRole from './AddRole';
import CardApiToken from './CardApiToken';
import { SettingCardItem } from './Common';

const CardKB = () => {
  const { kb_id } = useAppSelector(state => state.config);
  const dispatch = useDispatch();

  const [addOpen, setAddOpen] = useState(false);
  // name: the WeCom name of an account created by WeCom login (not in the
  // generated types yet)
  const [adminList, setAdminList] = useState<
    (V1KBUserListItemResp & { name?: string })[]
  >([]);

  const getUserList = () => {
    getApiV1KnowledgeBaseUserList({
      kb_id,
    }).then(res => {
      setAdminList(res || []);
    });
  };

  // three member permissions: implemented by this repository (see
  // IMPLEMENTED_FEATURES), not tied to the license edition
  const isPro = useFeatureValueSupported('adminPermissionControl');

  useEffect(() => {
    if (!kb_id) return;
    getUserList();
  }, [kb_id]);

  useEffect(() => {
    dispatch(setRefreshAdminRequest(getUserList));
  }, []);

  const onDeleteUser = (id: string) => {
    Modal.confirm({
      title: '删除管理员',
      content: '确定删除该管理员吗？',
      okButtonProps: {
        color: 'error',
      },
      onOk: () => {
        deleteApiV1KnowledgeBaseUserDelete({
          kb_id,
          user_id: id,
        }).then(() => {
          getUserList();
          message.success('删除成功');
        });
      },
    });
  };

  const onUpdateUserPermission = (
    id: string,
    perm: V1KBUserUpdateReq['perm'],
  ) => {
    patchApiV1KnowledgeBaseUserUpdate({
      kb_id,
      user_id: id,
      perm,
    }).then(() => {
      getUserList();
      message.success('更新成功');
    });
  };

  return (
    <Box
      sx={{
        width: 1000,
        margin: 'auto',
        pb: 4,
      }}
    >
      <SettingCardItem
        title='Wiki 站管理员'
        extra={
          <Button
            size='small'
            startIcon={<IconTianjiachengyuan />}
            onClick={() => setAddOpen(true)}
            sx={{ color: 'primary.main' }}
          >
            添加 Wiki 站管理员
          </Button>
        }
      >
        <Box
          sx={{
            borderRadius: '10px',
            border: '1px solid',
            borderColor: 'divider',
            overflow: 'auto',
            maxHeight: 300,
          }}
        >
          {adminList.map((it, idx) => (
            <Stack
              key={idx}
              direction={'row'}
              alignItems={'center'}
              gap={8}
              justifyContent={'space-between'}
              sx={{
                px: 2,
                py: 1,
                borderBottom: '1px solid',
                borderColor: 'divider',
                '&:last-of-type': {
                  borderBottom: 'none',
                },
              }}
            >
              <Stack
                direction={'row'}
                alignItems={'center'}
                gap={2}
                sx={{ flex: 1, minWidth: 0 }}
              >
                {/* <Avatar sx={{ width: 20, height: 20 }} /> */}
                <Ellipsis sx={{ fontSize: 14, flexShrink: 0, maxWidth: '50%' }}>
                  {memberLabel(it).primary}
                </Ellipsis>
                {memberLabel(it).secondary && (
                  <Ellipsis sx={{ fontSize: 12, color: 'text.tertiary' }}>
                    {memberLabel(it).secondary}
                  </Ellipsis>
                )}
              </Stack>

              <Stack direction={'row'} alignItems={'center'}>
                <Select
                  size='small'
                  sx={{ width: 180 }}
                  value={it.perms}
                  disabled={!isPro || it.role === 'admin'}
                  onChange={e =>
                    onUpdateUserPermission(
                      it.id!,
                      e.target.value as V1KBUserUpdateReq['perm'],
                    )
                  }
                >
                  <MenuItem
                    value={ConstsUserKBPermission.UserKBPermissionFullControl}
                  >
                    完全控制
                  </MenuItem>
                  <MenuItem
                    value={ConstsUserKBPermission.UserKBPermissionDocManage}
                  >
                    文档管理
                  </MenuItem>
                  <MenuItem
                    value={ConstsUserKBPermission.UserKBPermissionDataOperate}
                  >
                    数据运营
                  </MenuItem>
                </Select>

                <Tooltip
                  title={
                    it.role === 'admin'
                      ? '超级管理员不可被修改权限'
                      : '专业版可用'
                  }
                  placement='top'
                  arrow
                >
                  <InfoIcon
                    sx={{
                      color: 'text.secondary',
                      fontSize: 14,
                      ml: 1,
                      visibility:
                        !isPro || it.role === 'admin' ? 'visible' : 'hidden',
                    }}
                  />
                </Tooltip>
              </Stack>

              <Tooltip
                title={it.role === 'admin' ? '超级管理员不可被删除' : ''}
                placement='top'
                arrow
              >
                <IconIcon_tool_close
                  sx={{
                    fontSize: 16,
                    cursor: it.role === 'admin' ? 'not-allowed' : 'pointer',
                    color: it.role === 'admin' ? 'text.disabled' : 'error.main',
                  }}
                  onClick={() => {
                    if (it.role === 'admin') return;
                    onDeleteUser(it.id!);
                  }}
                />
              </Tooltip>
            </Stack>
          ))}
        </Box>
      </SettingCardItem>

      <CardApiToken />

      <AddRole
        open={addOpen}
        selectedIds={adminList.map(it => it.id!)}
        onCancel={() => setAddOpen(false)}
        onChanged={getUserList}
        onOk={() => {
          getUserList();
          setAddOpen(false);
        }}
      />
    </Box>
  );
};

export default CardKB;
