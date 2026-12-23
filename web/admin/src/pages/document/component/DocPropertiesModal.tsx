import Card from '@/components/Card';
import DragTree from '@/components/Drag/DragTree';
import { Form, FormItem } from '@/pages/setting/component/Common';
import { putApiV1NodeDetail } from '@/request/Node';
import {
  editNodePermission,
  getNodePermission,
  type NodePermission,
  type NodePermissionEdit,
} from '@/request/nodeAcl';
import {
  createNodeSummaryStream,
  subscribeNodeSummaryStream,
  type StreamSummaryEvent,
} from '@/request/nodeStream';
import { getApiProV1AuthGroupList } from '@/request/pro/AuthGroup';
import { GithubComChaitinPandaWikiProApiAuthV1AuthGroupListItem } from '@/request/pro/types';
import {
  ConstsNodeAccessPerm,
  DomainNodeGroupDetail,
  DomainNodeListItemResp,
  DomainNodeType,
} from '@/request/types';
import { useAppSelector } from '@/store';
import { convertToTree } from '@/utils/drag';
import { filterEmptyFolders } from '@/utils/tree';
import { Icon, Modal, message } from '@ctzhian/ui';
import {
  Alert,
  Autocomplete,
  Box,
  Button,
  Checkbox,
  FormControlLabel,
  Radio,
  RadioGroup,
  Stack,
  TextField,
  styled,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useRef, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { useFeatureValueSupported } from '@/hooks';
import { IconShuaxin } from '@panda-wiki/icons';
import SSEClient from '@/utils/fetch';
import {
  ANSWER_WIDER_WARNING,
  ATTACHMENT_WARNING,
  answerWider,
  botGroupsWarning,
  isRestricted,
  withWidenConfirm,
} from '@/utils/nodeAcl';
import { askWidenConfirm } from '@/utils/widenConfirm';

interface DocPropertiesModalProps {
  open: boolean;
  onCancel: () => void;
  onOk: () => void;
  isBatch?: boolean;
  data: DomainNodeListItemResp[];
}

const StyledText = styled('div')(({ theme }) => ({
  color: theme.palette.text.secondary,
  fontSize: 16,
}));

// a user group as the group list returns it; bots: the bot identities in
// the group and its sub-groups (backend AuthGroupListItem.bots)
type GroupOption = GithubComChaitinPandaWikiProApiAuthV1AuthGroupListItem & {
  bots?: string[];
};

type Level = ConstsNodeAccessPerm | null;

const PER_OPTIONS = [
  {
    label: '完全开放',
    value: ConstsNodeAccessPerm.NodeAccessPermOpen,
  },
  {
    label: '部分开放',
    value: ConstsNodeAccessPerm.NodeAccessPermPartial,
  },
  {
    label: '完全禁止',
    value: ConstsNodeAccessPerm.NodeAccessPermClosed,
  },
];

const LEVEL_TEXT: Record<string, string> = {
  open: '完全开放',
  partial: '部分开放',
  closed: '完全禁止',
};

const groupIds = (list: GroupOption[]) => list.map(item => item.id!);

const sameGroups = (a: DomainNodeGroupDetail[], b: DomainNodeGroupDetail[]) =>
  a.length === b.length &&
  a.every(x => b.some(y => y.auth_group_id === x.auth_group_id));

const DocPropertiesModal = ({
  open,
  onCancel,
  data,
  onOk,
  isBatch = false,
}: DocPropertiesModalProps) => {
  const { kb_id, nav_id } = useAppSelector(state => state.config);
  const [loading, setLoading] = useState(false);
  const [summaryLoading, setSummaryLoading] = useState(false);
  const sseClientRef = useRef<SSEClient<StreamSummaryEvent> | null>(null);
  const [userGroups, setUserGroups] = useState<GroupOption[]>([]);
  const [inheritInfo, setInheritInfo] = useState<NodePermission | null>(null);
  // "部分开放" (user groups) is available once visitor permissions are
  const partialSupported = useFeatureValueSupported('visitorPermissionControl');
  const isFolder =
    !isBatch && data?.[0]?.type === DomainNodeType.NodeTypeFolder;
  const hasFolder = data.some(
    item => item.type === DomainNodeType.NodeTypeFolder,
  );
  const {
    control,
    handleSubmit,
    setValue,
    reset,
    formState: { errors },
    watch,
  } = useForm({
    defaultValues: {
      name: '',
      // inherit: the parent folder's permissions (open at the top level)
      mode: 'custom' as 'inherit' | 'custom',
      answerable: ConstsNodeAccessPerm.NodeAccessPermOpen as Level,
      visitable: ConstsNodeAccessPerm.NodeAccessPermOpen as Level,
      visible: ConstsNodeAccessPerm.NodeAccessPermOpen as Level,
      // the answerable scope is the visitable one (the default)
      syncAnswer: true,
      applyToChildren: false,
      summary: '',
      answerable_groups: [] as GroupOption[],
      visitable_groups: [] as GroupOption[],
      visible_groups: [] as GroupOption[],
    },
  });

  const watchMode = watch('mode');
  const watchAnswerable = watch('answerable');
  const watchVisitable = watch('visitable');
  const watchVisible = watch('visible');
  const watchSyncAnswer = watch('syncAnswer');
  const watchVisitableGroups = watch('visitable_groups');
  const watchAnswerableGroups = watch('answerable_groups');

  // what may be asked about, as it will be saved
  const effAnswerable = watchSyncAnswer ? watchVisitable : watchAnswerable;
  const effAnswerableGroups = watchSyncAnswer
    ? watchVisitableGroups
    : watchAnswerableGroups;
  const custom = watchMode === 'custom';
  const botWarning =
    custom && effAnswerable === ConstsNodeAccessPerm.NodeAccessPermPartial
      ? botGroupsWarning(effAnswerableGroups)
      : '';
  const answerWarning =
    custom &&
    !watchSyncAnswer &&
    answerWider(
      { level: watchVisitable, groups: groupIds(watchVisitableGroups) },
      { level: watchAnswerable, groups: groupIds(watchAnswerableGroups) },
    );
  const restricted = custom
    ? isRestricted([watchVisible, watchVisitable, effAnswerable])
    : isRestricted([
        inheritInfo?.permissions?.visible,
        inheritInfo?.permissions?.visitable,
        inheritInfo?.permissions?.answerable,
      ]);

  const onGenerateSummary = () => {
    setSummaryLoading(true);
    let nextSummary = '';
    sseClientRef.current?.unsubscribe();
    sseClientRef.current = createNodeSummaryStream({
      onComplete: () => setSummaryLoading(false),
      onError: error => {
        setSummaryLoading(false);
        message.error(error.message || '生成摘要失败');
      },
    });
    setValue('summary', '');
    subscribeNodeSummaryStream(
      sseClientRef.current,
      {
        ids: [data[0].id!],
        kb_id: kb_id!,
      },
      event => {
        if (event.type === 'data') {
          nextSummary += event.content || '';
          setValue('summary', nextSummary);
          return;
        }
        if (event.type === 'error') {
          setSummaryLoading(false);
          message.error(event.content || event.error || '生成摘要失败');
          sseClientRef.current?.unsubscribe();
        }
      },
    );
  };

  const onSubmit = handleSubmit(async values => {
    const ids = data.map(item => item.id!);
    let body: NodePermissionEdit;
    if (values.mode === 'inherit') {
      body = { kb_id: kb_id!, ids, inherit: true };
    } else {
      if (!values.visible || !values.visitable || !values.answerable) {
        message.error('请为每一项权限选择一个范围');
        return;
      }
      const answerable = values.syncAnswer
        ? values.visitable
        : values.answerable;
      const answerableGroups = values.syncAnswer
        ? values.visitable_groups
        : values.answerable_groups;
      body = {
        kb_id: kb_id!,
        ids,
        permissions: {
          visible: values.visible,
          visitable: values.visitable,
          answerable,
        },
        visible_groups: groupIds(values.visible_groups),
        visitable_groups: groupIds(values.visitable_groups),
        answerable_groups: groupIds(answerableGroups),
      };
    }
    if (hasFolder && values.applyToChildren) {
      body.apply_to_children = true;
    }
    setLoading(true);
    try {
      // a change that lets more people in is confirmed first
      const { done } = await withWidenConfirm(
        confirm_widen => editNodePermission({ ...body, confirm_widen }),
        askWidenConfirm,
      );
      if (!done) return;
      if (!isBatch && !isFolder) {
        await putApiV1NodeDetail({
          id: data[0].id!,
          name: values.name,
          summary: values.summary,
          kb_id: kb_id!,
          nav_id: data[0].nav_id || nav_id || '',
        });
      }
      message.success('编辑成功');
      onOk();
    } catch {
      // the request client already showed the error
    } finally {
      setLoading(false);
    }
  });

  const tree = filterEmptyFolders(convertToTree(data));

  useEffect(() => {
    if (open && data) {
      if (partialSupported) {
        getApiProV1AuthGroupList({
          kb_id: kb_id!,
          page: 1,
          per_page: 9999,
        }).then(res => {
          setUserGroups((res.list || []) as GroupOption[]);
        });
      }
      if (isBatch) return;
      setValue('name', data[0].name!);
      setValue('summary', data[0].summary!);
      getNodePermission({
        kb_id: kb_id!,
        id: data[0].id!,
      }).then(res => {
        setInheritInfo(res);
        setValue('mode', res.inherit ? 'inherit' : 'custom');
        const permissions = res.permissions;
        if (permissions) {
          setValue('answerable', permissions.answerable || null);
          setValue('visitable', permissions.visitable || null);
          setValue('visible', permissions.visible || null);
        }
        const toOptions = (list?: DomainNodeGroupDetail[]) =>
          (list || []).map(item => ({
            id: item.auth_group_id,
            name: item.name,
            path: item.name,
          })) as GroupOption[];
        setValue('answerable_groups', toOptions(res.answerable_groups));
        setValue('visitable_groups', toOptions(res.visitable_groups));
        setValue('visible_groups', toOptions(res.visible_groups));
        // the two scopes are kept the same unless they already differ
        setValue(
          'syncAnswer',
          permissions?.answerable === permissions?.visitable &&
            sameGroups(res.answerable_groups || [], res.visitable_groups || []),
        );
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, data, partialSupported]);

  // the selected groups with their full path and bots, once the list is in
  useEffect(() => {
    if (!userGroups.length) return;
    const byId = new Map(userGroups.map(g => [g.id, g]));
    for (const key of [
      'answerable_groups',
      'visitable_groups',
      'visible_groups',
    ] as const) {
      const current = watch(key);
      if (current.some(g => byId.has(g.id) && !g.bots)) {
        setValue(
          key,
          current.map(g => byId.get(g.id) || g),
        );
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [userGroups, inheritInfo]);

  useEffect(() => {
    if (!open) {
      reset();
      setInheritInfo(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    return () => {
      sseClientRef.current?.unsubscribe();
    };
  }, []);

  const levelRadios = (
    name: 'answerable' | 'visitable' | 'visible',
    disabled = false,
  ) => (
    <Controller
      name={name}
      control={control}
      render={({ field }) => (
        <RadioGroup row {...field} value={field.value || ''} sx={{ gap: 2 }}>
          {PER_OPTIONS.map(option => (
            <FormControlLabel
              key={option.value}
              value={option.value}
              control={<Radio size='small' />}
              label={option.label}
              disabled={
                disabled ||
                (!partialSupported &&
                  option.value === ConstsNodeAccessPerm.NodeAccessPermPartial)
              }
            />
          ))}
        </RadioGroup>
      )}
    />
  );

  const groupPicker = (
    name: 'answerable_groups' | 'visitable_groups' | 'visible_groups',
    placeholder: string,
  ) => (
    <FormItem label=' '>
      <Controller
        name={name}
        control={control}
        render={({ field }) => (
          <Autocomplete
            {...field}
            fullWidth
            multiple
            options={userGroups}
            getOptionLabel={option => option.path || option.name || ''}
            renderOption={(props, option) => (
              <li {...props} key={option.id}>
                {option.path || option.name}
                {(option.bots || []).length > 0 && (
                  <Box
                    component='span'
                    sx={{ ml: 1, fontSize: 12, color: 'warning.main' }}
                  >
                    含机器人
                  </Box>
                )}
              </li>
            )}
            onChange={(_, value) => {
              field.onChange(value);
            }}
            isOptionEqualToValue={(option, value) => option.id === value.id}
            renderInput={params => (
              <TextField
                {...params}
                placeholder={placeholder}
                helperText={
                  field.value.length === 0 ? '不选用户组表示谁都不能' : ''
                }
              />
            )}
          />
        )}
      />
    </FormItem>
  );

  return (
    <Modal
      title={isBatch ? '批量设置权限' : isFolder ? '文件夹权限' : '文档属性'}
      open={open}
      onCancel={() => {
        sseClientRef.current?.unsubscribe();
        onCancel();
      }}
      width={700}
      okButtonProps={{
        loading: loading,
      }}
      onOk={onSubmit}
    >
      {isBatch && (
        <>
          <Box sx={{ fontSize: 14, mb: 1, color: 'text.secondary' }}>
            已选中
            <Box
              component={'span'}
              sx={{ fontWeight: 700, color: 'primary.main', px: 0.5 }}
            >
              {data.length}
            </Box>
            个文档或文件夹，设置权限
          </Box>
          <Card
            sx={{
              p: 2,
              maxHeight: '300px',
              overflowY: 'auto',
              bgcolor: 'background.paper3',
              '& .dndkit-drag-handle': {
                top: '-2px !important',
              },
            }}
          >
            <DragTree data={tree} readOnly={true} supportSelect={false} />
          </Card>
        </>
      )}

      <Form labelWidth={100} gap={3}>
        {isFolder && (
          <FormItem label='文件夹'>
            <StyledText>{data?.[0]?.name}</StyledText>
          </FormItem>
        )}
        {!isBatch && !isFolder && (
          <>
            <FormItem label='文档名称' required>
              <Controller
                name='name'
                control={control}
                rules={{ required: '文档名称不能为空' }}
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    error={!!errors.name}
                    helperText={errors.name?.message as string}
                  />
                )}
              />
            </FormItem>
            <FormItem label='创建时间'>
              <StyledText>
                {data?.[0]?.created_at
                  ? dayjs(data[0].created_at).format('YYYY-MM-DD HH:mm:ss')
                  : '-'}
              </StyledText>
            </FormItem>
            <FormItem label='创建者'>
              <StyledText>{data?.[0]?.creator}</StyledText>
            </FormItem>
            <FormItem label='修改时间'>
              <StyledText>
                {data?.[0]?.updated_at
                  ? dayjs(data[0].updated_at).format('YYYY-MM-DD HH:mm:ss')
                  : '-'}
              </StyledText>
            </FormItem>
            <FormItem label='修改者'>
              <StyledText>{data?.[0]?.editor}</StyledText>
            </FormItem>
          </>
        )}
        <FormItem label='权限来源' sx={{ mt: isBatch ? 2 : 0 }}>
          <Controller
            name='mode'
            control={control}
            render={({ field }) => (
              <RadioGroup row {...field} sx={{ gap: 2 }}>
                <FormControlLabel
                  value='inherit'
                  control={<Radio size='small' />}
                  label='继承上级文件夹'
                />
                <FormControlLabel
                  value='custom'
                  control={<Radio size='small' />}
                  label='自定义'
                />
              </RadioGroup>
            )}
          />
        </FormItem>
        {watchMode === 'inherit' && (
          <FormItem label=' '>
            <StyledText sx={{ fontSize: 14 }}>
              {isBatch
                ? '跟随各自的上级文件夹，上级权限改变时自动更新；在顶层时为完全开放。'
                : inheritInfo?.inherit && inheritInfo.permissions
                  ? `当前跟随${
                      inheritInfo.inherit_from
                        ? `“${inheritInfo.inherit_from.name}”`
                        : '顶层（完全开放）'
                    }：导航内可见 ${LEVEL_TEXT[inheritInfo.permissions.visible || ''] || '完全禁止'}，可被访问 ${
                      LEVEL_TEXT[inheritInfo.permissions.visitable || ''] ||
                      '完全禁止'
                    }，可被问答 ${
                      LEVEL_TEXT[inheritInfo.permissions.answerable || ''] ||
                      '完全禁止'
                    }。上级权限改变时自动更新。`
                  : '保存后跟随上级文件夹的权限，上级权限改变时自动更新；在顶层时为完全开放。'}
            </StyledText>
          </FormItem>
        )}

        {custom && (
          <>
            <FormItem label='导航内可见'>{levelRadios('visible')}</FormItem>
            {watchVisible === ConstsNodeAccessPerm.NodeAccessPermPartial &&
              groupPicker('visible_groups', '导航内可见的用户组')}

            <FormItem label='可被访问'>{levelRadios('visitable')}</FormItem>
            {watchVisitable === ConstsNodeAccessPerm.NodeAccessPermPartial &&
              groupPicker('visitable_groups', '可被访问的用户组')}

            <FormItem label='可被问答'>
              <Controller
                name='syncAnswer'
                control={control}
                render={({ field }) => (
                  <FormControlLabel
                    control={
                      <Checkbox
                        size='small'
                        checked={field.value}
                        onChange={(_, checked) => field.onChange(checked)}
                      />
                    }
                    label='与可被访问相同'
                  />
                )}
              />
            </FormItem>
            {!watchSyncAnswer && (
              <>
                <FormItem label=' '>{levelRadios('answerable')}</FormItem>
                {watchAnswerable ===
                  ConstsNodeAccessPerm.NodeAccessPermPartial &&
                  groupPicker('answerable_groups', '可被问答的用户组')}
              </>
            )}
          </>
        )}

        {hasFolder && (
          <FormItem label=' '>
            <Controller
              name='applyToChildren'
              control={control}
              render={({ field }) => (
                <FormControlLabel
                  control={
                    <Checkbox
                      size='small'
                      checked={field.value}
                      onChange={(_, checked) => field.onChange(checked)}
                    />
                  }
                  label='同时应用到所有子文档和子文件夹（它们改为继承）'
                />
              )}
            />
          </FormItem>
        )}

        {(answerWarning || botWarning || restricted) && (
          <Stack gap={1}>
            {answerWarning && (
              <Alert severity='warning'>{ANSWER_WIDER_WARNING}</Alert>
            )}
            {botWarning && <Alert severity='warning'>{botWarning}</Alert>}
            {restricted && <Alert severity='info'>{ATTACHMENT_WARNING}</Alert>}
          </Stack>
        )}

        {!isBatch && !isFolder && (
          <FormItem label='内容摘要' sx={{ alignItems: 'flex-start' }}>
            <Controller
              name='summary'
              control={control}
              render={({ field }) => (
                <Stack sx={{ flex: 1 }} alignItems='flex-start'>
                  <TextField
                    {...field}
                    fullWidth
                    error={!!errors.name}
                    helperText={errors.name?.message as string}
                    multiline
                    minRows={4}
                  />
                  <Button
                    sx={{ minWidth: 'auto', mt: 1 }}
                    onClick={onGenerateSummary}
                    disabled={loading || summaryLoading}
                    startIcon={
                      <IconShuaxin
                        sx={{
                          fontSize: '16px !important',
                          ...(summaryLoading
                            ? { animation: 'loadingRotate 1s linear infinite' }
                            : {}),
                        }}
                      />
                    }
                  >
                    AI 生成
                  </Button>
                </Stack>
              )}
            />
          </FormItem>
        )}
      </Form>
    </Modal>
  );
};

export default DocPropertiesModal;
