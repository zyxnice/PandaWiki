import { AuthSetting } from '@/api/type';
import { ConstsSourceType } from '@/request/pro/types';
import AccountCircleIcon from '@mui/icons-material/AccountCircle';
import {
  Box,
  FormControlLabel,
  Radio,
  RadioGroup,
  Stack,
  TextField,
  Select,
  MenuItem,
  Autocomplete,
  Chip,
} from '@mui/material';
import Avatar from '@/components/Avatar';
import NoData from '@/assets/images/nodata.png';
import { putApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import { DomainKnowledgeBaseDetail } from '@/request/types';
import { GithubComChaitinPandaWikiProApiAuthV1AuthItem } from '@/request/pro/types';
import UserGroup from './UserGroup';
import { getApiProV1AuthGet, postApiProV1AuthSet } from '@/request/pro/Auth';

import { getApiV1AuthGet, postApiV1AuthSet } from '@/request/Auth';
import { getWecomLoginConfig } from '@/request/wecom';

import { message, Table, Icon, Modal } from '@ctzhian/ui';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import { useEffect, useMemo, useState, useRef } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { useAppSelector } from '@/store';
import {
  BUSINESS_VERSION_PERMISSION,
  isFeatureImplemented,
} from '@/constant/version';
import { useFeatureValueSupported } from '@/hooks/useVersionFeature';
import { SettingCardItem, FormItem, SecretTextField } from './Common';
import { MemberName, MemberTime } from './MemberCells';
import { memberTableHeight } from '@/utils/authGroup';

interface CardAuthProps {
  kb: DomainKnowledgeBaseDetail;
  refresh: (value: AuthSetting) => void;
}

const EXTEND_CONSTS_SOURCE_TYPE = {
  ...ConstsSourceType,
  SourceTypePassword: 'password',
} as const;

type ExtendConstsSourceType =
  (typeof EXTEND_CONSTS_SOURCE_TYPE)[keyof typeof EXTEND_CONSTS_SOURCE_TYPE];

const LOGIN_METHODS: { value: ExtendConstsSourceType; label: string }[] = [
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword, label: '密码认证' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeDingTalk, label: '钉钉登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeFeishu, label: '飞书登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeWeCom, label: '企业微信登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeOAuth, label: 'OAuth 登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeCAS, label: 'CAS 登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeLDAP, label: 'LDAP 登录' },
  { value: EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub, label: 'GitHub 登录' },
];

// where GitHub sends the visitor back to: on the address the site is opened
// with, without the path of the knowledge base. Empty when the site has no
// domain of its own (listens on "*"): the backend then refuses the login,
// whatever address the visitor uses.
const githubCallbackUrl = (kb: DomainKnowledgeBaseDetail) => {
  const { base_url, hosts, ssl_ports, ports } = kb.access_settings || {};
  let origin = '';
  const host = hosts?.find(it => it !== '*');
  if (host) {
    const https = !!ssl_ports?.length;
    const list = (https ? ssl_ports : ports) || [];
    const usual = https ? 443 : 80;
    const port = !list.length || list.includes(usual) ? '' : `:${list[0]}`;
    origin = `${https ? 'https' : 'http'}://${host}${port}`;
  }
  try {
    if (base_url) origin = new URL(base_url).origin;
  } catch {
    // not a full address: the domain above
  }
  return origin && `${origin}/share/v1/openapi/github/callback`;
};

const CardAuth = ({ kb, refresh }: CardAuthProps) => {
  const { license, kb_id } = useAppSelector(state => state.config);
  const [isEdit, setIsEdit] = useState(false);
  const [scopeInputValue, setScopeInputValue] = useState('');
  const [memberList, setMemberList] = useState<
    GithubComChaitinPandaWikiProApiAuthV1AuthItem[]
  >([]);
  const {
    control,
    handleSubmit,
    setValue,
    watch,
    formState: { errors },
  } = useForm({
    defaultValues: {
      enabled: '1',
      password: '',
      client_id: '',
      client_secret: '',
      source_type: kb.access_settings?.source_type as ExtendConstsSourceType,
      agent_id: '',
      token_url: '',
      authorize_url: '',
      avatar_field: '',
      scopes: [] as string[],
      user_info_url: '',
      id_field: '',
      name_field: '',
      email_field: '',
      cas_url: '',
      cas_version: '2',
      proxy: '',
      // ldap
      bind_dn: '',
      bind_password: '',
      ldap_server_url: '',
      user_base_dn: '',
      user_filter: '',
    },
  });
  const sourceTypeRef = useRef(watch('source_type'));
  const source_type = watch('source_type');
  const userInfoUrl = watch('user_info_url');
  const enabled = watch('enabled');

  // WeCom login implemented by this fork's backend (credentials from WECOM_*
  // env); undefined until known
  const [wecomEnabled, setWecomEnabled] = useState<boolean>();
  useEffect(() => {
    getWecomLoginConfig()
      .then(res => setWecomEnabled(!!res?.enabled))
      .catch(() => setWecomEnabled(false));
  }, []);

  const onSubmit = handleSubmit(value => {
    Promise.all([
      putApiV1KnowledgeBaseDetail({
        id: kb.id!,
        access_settings: {
          ...kb.access_settings,
          simple_auth: {
            enabled:
              value.enabled === '2' &&
              source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword,
            password: value.password,
          },
          enterprise_auth: {
            enabled:
              value.enabled === '2' &&
              source_type !== EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword,
          },
          // without a login the method is not shown either: keep the stored one
          source_type:
            value.enabled === '2'
              ? (value.source_type as ConstsSourceType)
              : kb.access_settings?.source_type,
          is_forbidden: value.enabled === '3',
        },
      }),
      value.enabled === '2' &&
      source_type !== EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword &&
      (isBusiness || source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub)
        ? isBusiness
          ? postApiProV1AuthSet({
              kb_id,
              source_type: value.source_type as ConstsSourceType,
              client_id: value.client_id,
              client_secret: value.client_secret,
              agent_id: value.agent_id,
              token_url: value.token_url,
              authorize_url: value.authorize_url,
              scopes: value.scopes,
              user_info_url: value.user_info_url,
              id_field: value.id_field,
              name_field: value.name_field,
              avatar_field: value.avatar_field,
              email_field: value.email_field,
              cas_url: value.cas_url,
              cas_version: value.cas_version,
              proxy: value.proxy,
              // ldap
              bind_dn: value.bind_dn,
              bind_password: value.bind_password,
              ldap_server_url: value.ldap_server_url,
              user_base_dn: value.user_base_dn,
              user_filter: value.user_filter,
            })
          : postApiV1AuthSet({
              kb_id,
              source_type: value.source_type as 'github',
              client_id: value.client_id,
              client_secret: value.client_secret,
              proxy: value.proxy,
            })
        : Promise.resolve(),
    ]).then(() => {
      refresh({
        enabled: value.enabled === '2',
        password: value.password,
      });
      message.success('保存成功');
      setIsEdit(false);
    });
  });

  const isBusiness = useMemo(() => {
    return BUSINESS_VERSION_PERMISSION.includes(license.edition!);
  }, [license]);

  const isLocalWecom =
    !isBusiness &&
    !!wecomEnabled &&
    source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeWeCom;

  // the logins this repository implements: password, WeCom (turned on by the
  // deployment) and GitHub. The others are not shown.
  const isAvailable = (type?: string) =>
    isBusiness ||
    type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword ||
    (type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeWeCom &&
      wecomEnabled !== false) ||
    (type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub &&
      isFeatureImplemented('githubLogin'));

  // the login the knowledge base uses now, if this deployment does not have
  // it (saved by another build, or WeCom turned off): it stays selected and is
  // named, instead of looking like a knowledge base with a password
  const unavailable =
    kb.access_settings?.enterprise_auth?.enabled &&
    !isAvailable(kb.access_settings.source_type)
      ? kb.access_settings.source_type
      : undefined;

  // visitor user groups: implemented by this repository (see
  // IMPLEMENTED_FEATURES) for the logins whose members it lists (WeCom,
  // GitHub), not tied to the license edition
  const groupsImplemented = useFeatureValueSupported(
    'visitorPermissionControl',
  );
  const showUserGroup =
    isBusiness ||
    (groupsImplemented &&
      (isLocalWecom ||
        source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub));

  useEffect(() => {
    const kbSourceType = kb.access_settings?.source_type;
    const source_type =
      kbSourceType &&
      !kb.access_settings?.simple_auth?.enabled &&
      (isAvailable(kbSourceType) || kbSourceType === unavailable)
        ? kbSourceType
        : EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword;
    setValue('source_type', source_type);
    sourceTypeRef.current = source_type;
  }, [kb, isBusiness, wecomEnabled]);

  useEffect(() => {
    if (kb.access_settings?.simple_auth) {
      setValue('enabled', kb.access_settings.simple_auth.enabled ? '2' : '1');
      setValue('password', kb.access_settings.simple_auth.password ?? '');
    }
    if (kb.access_settings?.enterprise_auth?.enabled) {
      setValue('enabled', '2');
    }
    if (kb.access_settings?.is_forbidden) {
      setValue('enabled', '3');
    }
  }, [kb]);

  const getAuth = () => {
    if (isBusiness) {
      getApiProV1AuthGet({
        kb_id,
        source_type: source_type as ConstsSourceType,
      }).then(res => {
        if (!res) return;
        setMemberList(res.auths || []);
        setValue('client_id', res.client_id!);
        setValue('client_secret', res.client_secret!);
        setValue('agent_id', res.agent_id!);
        setValue('scopes', res.scopes || []);
        setValue('token_url', res.token_url!);
        setValue('authorize_url', res.authorize_url!);
        setValue('user_info_url', res.user_info_url!);
        setValue('id_field', res.id_field!);
        setValue('name_field', res.name_field!);
        setValue('avatar_field', res.avatar_field!);
        setValue('email_field', res.email_field!);
        setValue('cas_url', res.cas_url!);
        setValue('cas_version', res.cas_version!);
        setValue('proxy', res.proxy!);
        // ldap
        setValue('bind_dn', res.bind_dn!);
        setValue('bind_password', res.bind_password!);
        setValue('ldap_server_url', res.ldap_server_url!);
        setValue('user_base_dn', res.user_base_dn!);
        setValue('user_filter', res.user_filter!);
      });
    } else if (isLocalWecom) {
      getApiV1AuthGet({
        kb_id,
        source_type: source_type as ConstsSourceType,
      }).then(res => {
        setMemberList(res?.auths || []);
      });
    } else if (source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub) {
      getApiV1AuthGet({
        kb_id,
        source_type: source_type as ConstsSourceType,
      }).then(res => {
        if (!res) return;
        setMemberList(res.auths || []);
        setValue('client_id', res.client_id!);
        setValue('client_secret', res.client_secret!);
        setValue('proxy', res.proxy!);
      });
    }
  };

  useEffect(() => {
    if (!kb_id || enabled !== '2') return;
    getAuth();
  }, [kb_id, isBusiness, source_type, enabled, wecomEnabled]);

  const columns: ColumnType<GithubComChaitinPandaWikiProApiAuthV1AuthItem>[] = [
    {
      title: '用户名',
      dataIndex: 'username',
      render: (text: string, record) => {
        return (
          <Stack direction={'row'} alignItems={'center'} gap={1}>
            <Avatar
              src={record.avatar_url}
              sx={{ width: 20, height: 20, borderRadius: '50%' }}
            />

            <MemberName name={text} member={record} />
          </Stack>
        );
      },
    },
    {
      title: 'created_at',
      dataIndex: 'created_at',
      render: (_: string, record) => <MemberTime member={record} />,
    },
  ];

  const githubForm = () => {
    return (
      <>
        <FormItem label='Client ID' required>
          <Controller
            control={control}
            name='client_id'
            rules={{
              required: 'Client ID 不能为空',
            }}
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.client_id}
                helperText={errors.client_id?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Client Secret' required>
          <Controller
            control={control}
            name='client_secret'
            rules={{
              required: 'Client Secret 不能为空',
            }}
            render={({ field }) => (
              <SecretTextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.client_secret}
                helperText={errors.client_secret?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='代理地址'>
          <Controller
            control={control}
            name='proxy'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='回调地址'>
          <Box sx={{ fontSize: 14, color: 'text.secondary' }}>
            {githubCallbackUrl(kb)
              ? `在 GitHub OAuth App 里填写 ${githubCallbackUrl(kb)} 。`
              : 'GitHub 登录需要固定的域名：请先在“服务监听方式”填写域名，或在“网站基本信息”填写网址绝对路径前缀。'}
            任何 GitHub 用户都能登录，需要限制时请设置用户组和文档权限。
          </Box>
        </FormItem>
      </>
    );
  };

  const oauthForm = () => {
    return (
      <>
        <FormItem label='Access Token URL' required>
          <Controller
            control={control}
            rules={{
              required: 'Access Token URL 不能为空',
            }}
            name='token_url'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.token_url}
                helperText={errors.token_url?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Authorize URL' required>
          <Controller
            control={control}
            name='authorize_url'
            rules={{
              required: 'Authorize URL 不能为空',
            }}
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.authorize_url}
                helperText={errors.authorize_url?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Client ID' required>
          <Controller
            control={control}
            name='client_id'
            rules={{
              required: 'Client ID 不能为空',
            }}
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.client_id}
                helperText={errors.client_id?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Client Secret' required>
          <Controller
            control={control}
            name='client_secret'
            rules={{
              required: 'Client Secret 不能为空',
            }}
            render={({ field }) => (
              <SecretTextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.client_secret}
                helperText={errors.client_secret?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>

        <FormItem label='Scope' required>
          <Controller
            name='scopes'
            control={control}
            rules={{
              validate: value => {
                if (value.length === 0) {
                  return 'Scope 不能为空';
                }
                return true;
              },
            }}
            render={({ field }) => (
              <Autocomplete
                multiple
                id='scopes'
                fullWidth
                options={[]}
                value={field.value}
                inputValue={scopeInputValue}
                onChange={(_, value) => {
                  setIsEdit(true);
                  field.onChange(value);
                }}
                onInputChange={(_, value) => {
                  setScopeInputValue(value);
                }}
                freeSolo
                renderTags={(value: readonly string[], getTagProps) =>
                  value.map((option: string, index: number) => {
                    const { key, ...tagProps } = getTagProps({ index });
                    const label = `${option}`;
                    return <Chip key={key} label={label} {...tagProps} />;
                  })
                }
                renderInput={params => (
                  <TextField
                    {...params}
                    required
                    placeholder='请输入（可多个, 回车键确认）'
                    error={Boolean(errors.scopes)}
                    helperText={errors.scopes?.message as string}
                    fullWidth
                    onBlur={() => {
                      // 失去焦点时自动添加当前输入的值
                      const trimmedValue = scopeInputValue.trim();
                      if (trimmedValue && !field.value.includes(trimmedValue)) {
                        setIsEdit(true);
                        field.onChange([...field.value, trimmedValue]);
                        // 清空输入框
                        setScopeInputValue('');
                      }
                    }}
                  />
                )}
              />
            )}
          />
        </FormItem>
        <FormItem label='用户信息 URL' required>
          <Controller
            control={control}
            name='user_info_url'
            rules={{
              required: '用户信息 URL 不能为空',
            }}
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.user_info_url}
                helperText={errors.user_info_url?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        {userInfoUrl && (
          <>
            <FormItem label='ID 字段' required>
              <Controller
                control={control}
                name='id_field'
                rules={{
                  required: 'ID 字段 不能为空',
                }}
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    placeholder='请输入'
                    error={!!errors.id_field}
                    helperText={errors.id_field?.message}
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                  />
                )}
              />
            </FormItem>
            <FormItem label='用户名字段' required>
              <Controller
                control={control}
                name='name_field'
                rules={{
                  required: '用户名字段不能为空',
                }}
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    placeholder='请输入'
                    error={!!errors.name_field}
                    helperText={errors.name_field?.message}
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                  />
                )}
              />
            </FormItem>
            <FormItem label='头像字段' required>
              <Controller
                control={control}
                name='avatar_field'
                rules={{
                  required: '头像字段不能为空',
                }}
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    placeholder='请输入'
                    error={!!errors.avatar_field}
                    helperText={errors.avatar_field?.message}
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                  />
                )}
              />
            </FormItem>
            <FormItem label='邮箱字段' required>
              <Controller
                control={control}
                name='email_field'
                rules={{
                  required: '邮箱字段不能为空',
                }}
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    placeholder='请输入'
                    error={!!errors.email_field}
                    helperText={errors.email_field?.message}
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                  />
                )}
              />
            </FormItem>
          </>
        )}
      </>
    );
  };

  const casForm = () => {
    return (
      <>
        <FormItem label='CAS URL' required>
          <Controller
            control={control}
            rules={{
              required: 'CAS URL 不能为空',
            }}
            name='cas_url'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.cas_url}
                helperText={errors.cas_url?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='CAS Version' required>
          <Controller
            control={control}
            name='cas_version'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.cas_version}
                helperText={errors.cas_version?.message}
                select
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              >
                <MenuItem value='2'>2</MenuItem>
                <MenuItem value='3'>3</MenuItem>
              </TextField>
            )}
          />
        </FormItem>
      </>
    );
  };

  const passwordForm = () => {
    return (
      <FormItem label='访问口令' required>
        <Controller
          control={control}
          rules={{
            required: '访问口令不能为空',
          }}
          name='password'
          render={({ field }) => (
            <SecretTextField
              {...field}
              fullWidth
              placeholder='请输入'
              error={!!errors.password}
              helperText={errors.password?.message}
              onChange={e => {
                field.onChange(e.target.value);
                setIsEdit(true);
              }}
            />
          )}
        />
      </FormItem>
    );
  };

  const ldapForm = () => {
    return (
      <>
        <FormItem label='LDAP Server URL' required>
          <Controller
            control={control}
            rules={{
              required: 'LDAP Server URL 不能为空',
            }}
            name='ldap_server_url'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.cas_url}
                helperText={errors.ldap_server_url?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Bind DN' required>
          <Controller
            control={control}
            name='bind_dn'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.bind_dn}
                helperText={errors.bind_dn?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='Bind Password' required>
          <Controller
            control={control}
            name='bind_password'
            render={({ field }) => (
              <SecretTextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.bind_password}
                helperText={errors.bind_password?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='用户 Base DN' required>
          <Controller
            control={control}
            name='user_base_dn'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.user_base_dn}
                helperText={errors.user_base_dn?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
        <FormItem label='用户查询条件' required>
          <Controller
            control={control}
            name='user_filter'
            render={({ field }) => (
              <TextField
                {...field}
                fullWidth
                placeholder='请输入'
                error={!!errors.user_filter}
                helperText={errors.user_filter?.message}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem>
      </>
    );
  };

  return (
    <>
      <SettingCardItem
        title='访问认证'
        isEdit={isEdit}
        onSubmit={onSubmit}
        more={{
          type: 'link',
          href: 'https://pandawiki.docs.baizhi.cloud/node/01986040-602c-736c-b99f-0b3cb9bb89e5',
          target: '_blank',
          text: '使用方法',
        }}
      >
        <FormItem label='访问控制'>
          <Controller
            control={control}
            name='enabled'
            render={({ field }) => (
              <RadioGroup
                row
                {...field}
                value={field.value}
                onChange={e => {
                  field.onChange(e.target.value);
                  setIsEdit(true);
                }}
              >
                <FormControlLabel
                  value={'1'}
                  control={<Radio size='small' />}
                  label={<Box sx={{ width: 65 }}>完全公开</Box>}
                />
                <FormControlLabel
                  value={'2'}
                  control={<Radio size='small' />}
                  label={<Box sx={{ width: 65 }}>需要认证</Box>}
                />
                <FormControlLabel
                  value={'3'}
                  control={<Radio size='small' />}
                  label={<Box sx={{ width: 65 }}>禁止访问</Box>}
                />
              </RadioGroup>
            )}
          />
        </FormItem>

        {enabled === '2' && (
          <>
            <FormItem label='登录方式'>
              <Controller
                control={control}
                name='source_type'
                render={({ field }) => (
                  <Select
                    {...field}
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                    MenuProps={{
                      sx: {
                        '.Mui-disabled': {
                          opacity: '1 !important',
                          color: 'text.disabled',
                        },
                      },
                    }}
                    fullWidth
                    sx={{
                      height: 52,
                    }}
                  >
                    {LOGIN_METHODS.filter(
                      it => isAvailable(it.value) || it.value === unavailable,
                    ).map(it => (
                      <MenuItem key={it.value} value={it.value}>
                        {it.label}
                        {it.value === unavailable && '（当前部署不支持）'}
                      </MenuItem>
                    ))}
                  </Select>
                )}
              />
            </FormItem>

            {isLocalWecom && (
              <FormItem label='应用凭据'>
                <Box sx={{ fontSize: 14, color: 'text.secondary' }}>
                  企业微信 CorpID / AgentID / Secret
                  由部署环境变量（WECOM_*）配置， 成员白名单见运维手册。
                </Box>
              </FormItem>
            )}

            {source_type === unavailable && (
              <FormItem label=''>
                <Box sx={{ fontSize: 14, color: 'warning.main' }}>
                  访客现在无法登录：当前部署不支持这种登录方式。已保存的配置会保留，请改用其他登录方式。
                </Box>
              </FormItem>
            )}

            {isBusiness &&
              [
                ConstsSourceType.SourceTypeDingTalk,
                ConstsSourceType.SourceTypeFeishu,
                ConstsSourceType.SourceTypeWeCom,
              ].includes(source_type as ConstsSourceType) && (
                <>
                  <FormItem label='Client ID' required>
                    <Controller
                      control={control}
                      name='client_id'
                      rules={{
                        required: {
                          value: true,
                          message: 'Client Id 不能为空',
                        },
                      }}
                      render={({ field }) => (
                        <TextField
                          {...field}
                          onChange={e => {
                            field.onChange(e.target.value);
                            setIsEdit(true);
                          }}
                          fullWidth
                          placeholder='请输入'
                          error={!!errors.client_id}
                          helperText={errors.client_id?.message}
                        />
                      )}
                    />
                  </FormItem>
                  <FormItem label='Client Secret' required>
                    <Controller
                      control={control}
                      name='client_secret'
                      rules={{
                        required: {
                          value: true,
                          message: ' Client Secret 不能为空',
                        },
                      }}
                      render={({ field }) => (
                        <SecretTextField
                          {...field}
                          fullWidth
                          onChange={e => {
                            field.onChange(e.target.value);
                            setIsEdit(true);
                          }}
                          placeholder='请输入'
                          error={!!errors.client_secret}
                          helperText={errors.client_secret?.message}
                        />
                      )}
                    />
                  </FormItem>
                  {source_type === ConstsSourceType.SourceTypeWeCom && (
                    <FormItem label='Agent ID' required>
                      <Controller
                        control={control}
                        name='agent_id'
                        rules={{
                          required: {
                            value: true,
                            message: 'Agent ID  不能为空',
                          },
                        }}
                        render={({ field }) => (
                          <TextField
                            {...field}
                            fullWidth
                            onChange={e => {
                              field.onChange(e.target.value);
                              setIsEdit(true);
                            }}
                            placeholder='请输入'
                            error={!!errors.agent_id}
                            helperText={errors.agent_id?.message}
                          />
                        )}
                      />
                    </FormItem>
                  )}
                </>
              )}

            {isBusiness &&
              source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeOAuth &&
              oauthForm()}
            {isBusiness &&
              source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeCAS &&
              casForm()}
            {isBusiness &&
              source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeLDAP &&
              ldapForm()}
            {source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword &&
              passwordForm()}
            {source_type === EXTEND_CONSTS_SOURCE_TYPE.SourceTypeGitHub &&
              githubForm()}
          </>
        )}
      </SettingCardItem>{' '}
      {enabled === '2' &&
        source_type !== unavailable &&
        source_type !== EXTEND_CONSTS_SOURCE_TYPE.SourceTypePassword && (
          <>
            {showUserGroup && (
              <UserGroup
                memberList={memberList}
                enabled={enabled}
                sourceType={source_type}
                wecomSaved={
                  !!kb.access_settings?.enterprise_auth?.enabled &&
                  kb.access_settings.source_type ===
                    ConstsSourceType.SourceTypeWeCom
                }
                getAuth={getAuth}
              />
            )}
            <SettingCardItem title='成员'>
              <Table
                columns={columns}
                dataSource={memberList}
                showHeader={false}
                rowKey='id'
                height={memberTableHeight(memberList.length, '400px')}
                size='small'
                sx={{
                  '.MuiTableContainer-root': {
                    maxHeight: 400,
                    border: '1px dashed',
                    borderColor: 'divider',
                    borderRadius: '10px',
                    borderBottom: 'none',
                  },

                  '.MuiTableCell-root': {
                    px: '16px !important',
                    height: 'auto !important',
                  },
                  '.MuiTableRow-root': {
                    '&:hover': {
                      '.MuiTableCell-root': {
                        backgroundColor: 'transparent !important',
                      },
                    },
                  },
                }}
                renderEmpty={
                  <Stack alignItems={'center'}>
                    <img src={NoData} width={124} />
                    <Box>暂无数据</Box>
                  </Stack>
                }
              />
            </SettingCardItem>
          </>
        )}
    </>
  );
};

export default CardAuth;
