import { useEffect, useMemo, useState, KeyboardEvent, useRef } from 'react';
import { postApiProV1AuthGroupCreate } from '@/request/pro/AuthGroup';
import { updateAuthGroup } from '@/request/authGroup';
import { useSubmitOnce } from '@/hooks/useSubmitOnce';
import {
  BOT_MEMBER_WARNING,
  BOT_SOURCE_TYPES,
  memberChange,
  memberTableHeight,
  splitMembers,
} from '@/utils/authGroup';
import {
  Alert,
  TextField,
  Box,
  Stack,
  Tooltip,
  IconButton,
  Button,
  ClickAwayListener,
} from '@mui/material';
import { Modal, Table, message } from '@ctzhian/ui';
import NoData from '@/assets/images/nodata.png';
import { useForm, Controller } from 'react-hook-form';
import { FormItem } from './Common';
import { MemberName, MemberTime } from './MemberCells';
import { useAppSelector } from '@/store';
import { ColumnType } from '@ctzhian/ui/dist/Table';
import SearchIcon from '@mui/icons-material/Search';
import type { SyncedMember } from '@/utils/authGroupSync';
import {
  GithubComChaitinPandaWikiProApiAuthV1AuthGroupListItem,
  GithubComChaitinPandaWikiProApiAuthV1AuthItem,
} from '@/request/pro/types';

interface UserGroupModalProps {
  data?: GithubComChaitinPandaWikiProApiAuthV1AuthGroupListItem;
  open: boolean;
  onCancel: () => void;
  onOk: () => void;
  userList: GithubComChaitinPandaWikiProApiAuthV1AuthItem[];
  type: 'add' | 'edit';
}

const UserGroupModal = ({
  data,
  open,
  onCancel,
  userList,
  onOk,
  type,
}: UserGroupModalProps) => {
  const { kb_id } = useAppSelector(state => state.config);
  const [selectedRowKeys, setSelectedRowKeys] = useState<number[]>(
    data?.auth_ids || [],
  );
  const [usernameFilterOpen, setUsernameFilterOpen] = useState(false);
  const [usernameFilter, setUsernameFilter] = useState('');
  const [usernameInput, setUsernameInput] = useState('');
  const usernameTooltipContentRef = useRef<HTMLDivElement | null>(null);
  const hasUsernameFilter = !!usernameFilter || usernameInput.trim().length > 0;

  const handleApplyUsernameFilter = () => {
    setUsernameFilter(usernameInput.trim());
    setUsernameFilterOpen(false);
  };

  const handleResetUsernameFilter = () => {
    setUsernameInput('');
    setUsernameFilter('');
    setUsernameFilterOpen(false);
  };

  const handleUsernameClickAway = (event: MouseEvent | TouchEvent) => {
    if (usernameTooltipContentRef.current?.contains(event.target as Node)) {
      return;
    }
    setUsernameFilterOpen(false);
  };

  const handleUsernameInputEnter = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      handleApplyUsernameFilter();
    }
  };

  // bots are listed apart: whoever can use a bot gets what its groups may
  // ask about
  const { people, bots } = useMemo(() => splitMembers(userList), [userList]);
  const filteredUserList = useMemo(() => {
    if (!usernameFilter) return people;
    const text = usernameFilter.toLowerCase();
    return people.filter(user =>
      [user.username, (user as SyncedMember).account].some(v =>
        (v || '').toLowerCase().includes(text),
      ),
    );
  }, [people, usernameFilter]);
  const botIds = useMemo(() => new Set(bots.map(b => b.id!)), [bots]);
  const selectedBots = selectedRowKeys.filter(id => botIds.has(id));
  const columns: ColumnType<GithubComChaitinPandaWikiProApiAuthV1AuthItem>[] = [
    {
      title: (
        <Stack direction={'row'} alignItems={'center'} gap={0.5}>
          <Box component={'span'}>用户名</Box>
          <ClickAwayListener onClickAway={handleUsernameClickAway}>
            <Tooltip
              open={usernameFilterOpen}
              disableFocusListener
              disableHoverListener
              disableTouchListener
              title={
                <Stack gap={1} ref={usernameTooltipContentRef}>
                  <TextField
                    size='small'
                    autoFocus
                    value={usernameInput}
                    onChange={e => setUsernameInput(e.target.value)}
                    onKeyDown={handleUsernameInputEnter}
                    placeholder='输入用户名或账号筛选'
                    sx={{ minWidth: 200 }}
                  />
                  <Stack
                    direction={'row'}
                    justifyContent={'space-between'}
                    alignItems={'center'}
                    gap={1}
                  >
                    <Button
                      variant='text'
                      size='small'
                      color='primary'
                      onClick={handleResetUsernameFilter}
                      disabled={!hasUsernameFilter}
                    >
                      重置
                    </Button>
                    <Button
                      variant='contained'
                      size='small'
                      onClick={handleApplyUsernameFilter}
                    >
                      确定
                    </Button>
                  </Stack>
                </Stack>
              }
              slotProps={{
                tooltip: {
                  sx: {
                    bgcolor: 'background.paper',
                    color: 'text.primary',
                    boxShadow: 3,
                    p: 1.5,
                  },
                },
              }}
            >
              <IconButton
                size='small'
                color={usernameFilter ? 'primary' : 'default'}
                sx={{ ml: 0.5 }}
                onClick={event => {
                  event.stopPropagation();
                  setUsernameInput(usernameFilter);
                  setUsernameFilterOpen(prev => !prev);
                }}
              >
                <SearchIcon sx={{ fontSize: 16 }} />
              </IconButton>
            </Tooltip>
          </ClickAwayListener>
        </Stack>
      ),
      dataIndex: 'username',
      render: (text: string, record) => {
        return (
          <Stack direction={'row'} alignItems={'center'} gap={1}>
            <MemberName name={text} member={record} />
          </Stack>
        );
      },
    },
    {
      title: '时间',
      dataIndex: 'created_at',
      render: (_: string, record) => <MemberTime member={record} />,
    },
  ];

  const botColumns: ColumnType<GithubComChaitinPandaWikiProApiAuthV1AuthItem>[] =
    [
      {
        title: '机器人',
        dataIndex: 'username',
        render: (text: string, record) => (
          <Stack direction={'row'} alignItems={'center'} gap={1}>
            {BOT_SOURCE_TYPES[record.source_type || ''] || text}
          </Stack>
        ),
      },
    ];

  const {
    control,
    handleSubmit,
    reset,
    setValue,
    formState: { errors },
  } = useForm({
    defaultValues: {
      name: '',
    },
  });
  const submit = handleSubmit(async values => {
    if (type === 'edit' && data) {
      // only what changed in this dialog: members another administrator
      // added or removed meanwhile are kept
      await updateAuthGroup({
        name: values.name,
        kb_id,
        id: data.id!,
        ...memberChange(data.auth_ids || [], selectedRowKeys),
      }).then(() => {
        message.success('编辑成功');
        onOk();
      });
    } else if (type === 'add') {
      await postApiProV1AuthGroupCreate({
        name: values.name,
        ids: selectedRowKeys,
        kb_id,
        parent_id:
          (data?.id as 'root' | number) === 'root' ? undefined : data?.id,
      }).then(() => {
        message.success('添加成功');
        onOk();
      });
    }
  });
  const [submitting, onSubmit] = useSubmitOnce(submit, open);

  useEffect(() => {
    if (type === 'edit' && data) {
      setSelectedRowKeys(data?.auth_ids || []);
      setValue('name', data?.name || '');
    }
  }, [data, type]);

  useEffect(() => {
    if (!open) {
      reset();
      setSelectedRowKeys([]);
      setUsernameFilter('');
      setUsernameInput('');
      setUsernameFilterOpen(false);
    }
  }, [open]);

  return (
    <Modal
      title={type === 'add' ? '添加用户组' : '编辑用户组'}
      open={open}
      // closed and opened again, it could be submitted a second time
      onCancel={() => !submitting && onCancel()}
      cancelButtonProps={{ disabled: submitting }}
      okButtonProps={{ loading: submitting }}
      onOk={onSubmit}
      width={660}
    >
      <FormItem label='用户组名称' vertical required>
        <Controller
          control={control}
          name='name'
          rules={{ required: '请输入用户组名称' }}
          render={({ field }) => (
            <TextField
              {...field}
              fullWidth
              placeholder='请输入用户组名称'
              helperText={errors.name?.message}
              error={!!errors.name}
            />
          )}
        />
      </FormItem>
      <Table
        columns={columns}
        dataSource={filteredUserList}
        rowKey='id'
        size='small'
        height={memberTableHeight(filteredUserList.length, '400px')}
        updateScrollTop={false}
        sx={{
          mt: 2,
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
        }}
        pagination={false}
        rowSelection={{
          hideSelectAll: true,
          selectedRowKeys: selectedRowKeys.filter(id => !botIds.has(id)),
          // @ts-expect-error 类型错误
          onChange: (keys: number[]) => {
            // the people of the current filter; bots and people hidden by
            // the filter keep their selection
            const shown = new Set(filteredUserList.map(u => u.id!));
            setSelectedRowKeys(prev => [
              ...new Set([...prev.filter(id => !shown.has(id)), ...keys]),
            ]);
          },
        }}
        renderEmpty={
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
        }
      />
      {bots.length > 0 && (
        <Box sx={{ mt: 2 }}>
          <Box sx={{ fontSize: 14, fontWeight: 'bold', mb: 1 }}>机器人</Box>
          <Alert severity={selectedBots.length ? 'warning' : 'info'}>
            {BOT_MEMBER_WARNING}
          </Alert>
          <Table
            columns={botColumns}
            dataSource={bots}
            rowKey='id'
            size='small'
            showHeader={false}
            updateScrollTop={false}
            pagination={false}
            sx={{
              mt: 1,
              '& .MuiTableCell-root': {
                height: 40,
                '&:first-of-type': { pl: 2 },
              },
            }}
            rowSelection={{
              hideSelectAll: true,
              selectedRowKeys: selectedBots,
              // @ts-expect-error 类型错误
              onChange: (keys: number[]) => {
                setSelectedRowKeys(prev => [
                  ...new Set([...prev.filter(id => !botIds.has(id)), ...keys]),
                ]);
              },
            }}
          />
        </Box>
      )}
    </Modal>
  );
};

export default UserGroupModal;
