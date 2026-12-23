import { postApiV1UserCreate } from '@/request/User';
import { postApiV1KnowledgeBaseUserInvite } from '@/request/KnowledgeBase';
import Card from '@/components/Card';
import { copyText, generatePassword } from '@/utils';
import { CheckCircle } from '@mui/icons-material';
import { Box, Button, MenuItem, Select, Stack, TextField } from '@mui/material';
import { FormItem } from '@/components/Form';
import { Modal } from '@ctzhian/ui';
import { useState, useEffect, useRef } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { useAppSelector } from '@/store';
import { useFeatureValueSupported } from '@/hooks';
import { useSubmitOnce } from '@/hooks/useSubmitOnce';
import { ConstsUserKBPermission, V1KBUserInviteReq } from '@/request/types';

type Role = 'admin' | 'user';

const PERM_MAP = {
  [ConstsUserKBPermission.UserKBPermissionFullControl]: '完全控制',
  [ConstsUserKBPermission.UserKBPermissionDocManage]: '文档管理',
  [ConstsUserKBPermission.UserKBPermissionDataOperate]: '数据运营',
};

const MemberAdd = ({ refresh }: { refresh: () => void }) => {
  const [addMember, setAddMember] = useState(false);
  const [password, setPassword] = useState('');
  // The password sent for an account that is not known to exist yet. With
  // another one, submitting again after the answer was lost would not be the
  // same request (request/writeGuard.ts), and the password shown not the real one.
  const pending = useRef({ account: '', password: '' });
  const { kbList, refreshAdminRequest } = useAppSelector(state => state.config);

  const {
    control,
    handleSubmit,
    formState: { errors },
    reset,
    watch,
    setValue,
  } = useForm({
    defaultValues: {
      account: '',
      role: 'user' as Role,
      kb_id: '',
      perm: '' as V1KBUserInviteReq['perm'],
    },
  });

  const account = watch('account');
  const watchRole = watch('role');
  const watchKbId = watch('kb_id');

  useEffect(() => {
    if (watchKbId) {
      setValue('perm', ConstsUserKBPermission.UserKBPermissionFullControl);
    }
  }, [watchKbId]);

  const copyUserInfo = ({
    account,
    password,
  }: {
    account: string;
    password: string;
  }) => {
    copyText(`用户名: ${account}\n密码: ${password}`, () => {
      setPassword('');
      reset();
    });
  };

  const submit = handleSubmit(async data => {
    if (pending.current.account !== data.account)
      pending.current = { account: data.account, password: generatePassword() };
    const { password } = pending.current;
    const res = await postApiV1UserCreate({
      account: data.account,
      password,
      role: data.role,
    });
    pending.current = { account: '', password: '' };
    // the account exists now: its password has to be shown whatever happens
    // to the invitation below
    setPassword(password);
    setAddMember(false);
    refresh();
    if (data.kb_id && data.role === 'user') {
      await postApiV1KnowledgeBaseUserInvite({
        kb_id: data.kb_id,
        // @ts-expect-error 类型错误
        user_id: res.id,
        perm: data.perm,
      });
      refresh();
      if (location.pathname.startsWith('/setting')) {
        refreshAdminRequest();
      }
    }
  });
  const [submitting, onSubmit] = useSubmitOnce(submit, addMember);

  // three member permissions: implemented by this repository (see
  // IMPLEMENTED_FEATURES), not tied to the license edition
  const isPro = useFeatureValueSupported('adminPermissionControl');

  return (
    <>
      <Button
        size='small'
        variant='outlined'
        onClick={() => setAddMember(true)}
      >
        添加新管理员
      </Button>
      <Modal
        title={
          <Stack direction='row' alignItems='center' gap={1}>
            <CheckCircle sx={{ color: 'success.main' }} />
            新用户创建成功
          </Stack>
        }
        open={!!password}
        closable={false}
        cancelText='关闭'
        onCancel={() => {
          setPassword('');
          reset();
        }}
        okText='复制用户信息'
        okButtonProps={{
          sx: { minWidth: '120px' },
        }}
        onOk={() => copyUserInfo({ account, password })}
      >
        <Card sx={{ p: 2, fontSize: 14, bgcolor: 'background.paper3' }}>
          <Stack direction={'row'}>
            <Box sx={{ width: 80 }}>用户名</Box>
            <Box sx={{ fontWeight: 700 }}>{account}</Box>
          </Stack>
          <Stack direction={'row'} sx={{ mt: 1 }}>
            <Box sx={{ width: 80 }}>密码</Box>
            <Box sx={{ fontWeight: 700 }}>{password}</Box>
          </Stack>
        </Card>
      </Modal>
      <Modal
        title='添加新管理员'
        open={addMember}
        // closed and opened again, it could be submitted a second time
        onCancel={() => {
          if (submitting) return;
          setAddMember(false);
          reset();
        }}
        cancelButtonProps={{ disabled: submitting }}
        onOk={onSubmit}
        okButtonProps={{ loading: submitting }}
      >
        <FormItem label='用户名' required>
          <Controller
            control={control}
            name='account'
            rules={{
              required: {
                value: true,
                message: '用户名不能为空',
              },
            }}
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                autoFocus
                placeholder='输入用户名'
                error={!!errors.account}
                helperText={errors.account?.message}
              />
            )}
          />
        </FormItem>

        <FormItem label='角色' required sx={{ mt: 2 }}>
          <Controller
            control={control}
            name='role'
            render={({ field }) => (
              <TextField {...field} fullWidth select>
                <MenuItem value='user'>普通管理员</MenuItem>
                <MenuItem value='admin'>超级管理员</MenuItem>
              </TextField>
            )}
          />
        </FormItem>

        {watchRole === 'user' && (
          <>
            <FormItem label='wiki 站' sx={{ mt: 2 }}>
              <Controller
                control={control}
                name='kb_id'
                render={({ field }) => (
                  <Select
                    {...field}
                    fullWidth
                    displayEmpty
                    renderValue={(value: string) =>
                      value ? (
                        kbList?.find(i => i.id === value)?.name || value
                      ) : (
                        <Box sx={{ color: '#9e9fa3' }}>请选择</Box>
                      )
                    }
                    sx={{ height: 52 }}
                  >
                    {kbList?.map(item => (
                      <MenuItem key={item.id} value={item.id}>
                        {item.name}
                      </MenuItem>
                    ))}
                  </Select>
                )}
              />
            </FormItem>
            <FormItem label='权限' sx={{ mt: 2 }}>
              <Controller
                control={control}
                name='perm'
                render={({ field }) => (
                  <Select
                    {...field}
                    fullWidth
                    displayEmpty
                    sx={{ height: 52 }}
                    MenuProps={{
                      sx: {
                        '.Mui-disabled': {
                          opacity: '1 !important',
                          color: 'text.disabled',
                        },
                      },
                    }}
                    renderValue={(value: V1KBUserInviteReq['perm']) => {
                      return value ? (
                        PERM_MAP[value]
                      ) : (
                        <Box sx={{ color: '#9e9fa3' }}>请选择</Box>
                      );
                    }}
                  >
                    <MenuItem
                      value={ConstsUserKBPermission.UserKBPermissionFullControl}
                    >
                      完全控制
                    </MenuItem>

                    <MenuItem
                      value={ConstsUserKBPermission.UserKBPermissionDocManage}
                      disabled={!isPro}
                    >
                      文档管理
                    </MenuItem>

                    <MenuItem
                      value={ConstsUserKBPermission.UserKBPermissionDataOperate}
                      disabled={!isPro}
                    >
                      数据运营
                    </MenuItem>
                  </Select>
                )}
              />
            </FormItem>
          </>
        )}
      </Modal>
    </>
  );
};

export default MemberAdd;
