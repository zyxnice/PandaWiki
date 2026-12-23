import { useEffect, useState } from 'react';
import { SettingCardItem } from '../Common';
import { Modal, message } from '@ctzhian/ui';
import { Box } from '@mui/material';
import { postApiProV1AuthGroupSync } from '@/request/pro/AuthOrg';
import {
  GithubComChaitinPandaWikiProApiAuthV1AuthItem,
  ConstsSourceType,
  GithubComChaitinPandaWikiProApiAuthV1AuthGroupTreeItem,
} from '@/request/pro/types';
import UserGroupModal from '../UserGroupModal';
import { useAppSelector } from '@/store';
import {
  getApiProV1AuthGroupTree,
  patchApiProV1AuthGroupMove,
  deleteApiProV1AuthGroupDelete,
} from '@/request/pro/AuthGroup';
import GroupTree from './GroupTree';
import { isFeatureImplemented } from '@/constant/version';
import { getAuthGroupBrief } from '@/request/authGroup';
import { deleteGroupWarning, moveGroupWarning } from '@/utils/authGroup';

type GroupNode = GithubComChaitinPandaWikiProApiAuthV1AuthGroupTreeItem;

const findGroup = (list: GroupNode[], id: number): GroupNode | undefined => {
  for (const it of list) {
    if (it.id === id) return it;
    const found = findGroup(it.children || [], id);
    if (found) return found;
  }
  return undefined;
};

const findParentId = (list: GroupNode[], id: number) =>
  findGroup(list, id)?.parent_id;

interface UserGroupProps {
  enabled: string;
  memberList: GithubComChaitinPandaWikiProApiAuthV1AuthItem[];
  sourceType: ConstsSourceType;
  getAuth: () => void;
}

const UserGroup = ({
  enabled,
  memberList,
  sourceType,
  getAuth,
}: UserGroupProps) => {
  const { kb_id } = useAppSelector(state => state.config);
  const [userGroupModalOpen, setUserGroupModalOpen] = useState(false);
  const [userGroupModalType, setUserGroupModalType] = useState<'add' | 'edit'>(
    'add',
  );
  const [syncLoading, setSyncLoading] = useState(false);
  const [userGroupModalData, setUserGroupModalData] =
    useState<GithubComChaitinPandaWikiProApiAuthV1AuthGroupTreeItem>();
  const [userGroupTree, setUserGroupTree] = useState<
    GithubComChaitinPandaWikiProApiAuthV1AuthGroupTreeItem[]
  >([]);

  const onDeleteUserGroup = async (id: number) => {
    // how many documents are granted to the group, so the administrator
    // knows what the deletion takes away
    const brief = await getAuthGroupBrief({ kb_id, id });
    if (brief.children?.length) {
      message.error('请先删除或移走它的子用户组');
      return;
    }
    Modal.confirm({
      title: '删除用户组',
      content: deleteGroupWarning(brief.node_count || 0),
      okButtonProps: {
        color: 'error',
      },
      onOk: () => {
        deleteApiProV1AuthGroupDelete({
          id,
          kb_id,
        }).then(() => {
          message.success('删除成功');
          getUserGroup();
        });
      },
    });
  };

  const getUserGroup = () => {
    getApiProV1AuthGroupTree({ kb_id }).then(res => {
      setUserGroupTree(res?.list || []);
    });
  };
  useEffect(() => {
    if (!kb_id || enabled !== '2') return;
    getUserGroup();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kb_id, enabled]);

  const handleMove = async ({
    id,
    newParentId,
    prev_id,
    next_id,
  }: {
    id: number;
    newParentId?: number;
    prev_id?: number;
    next_id?: number;
  }) => {
    const oldParentId = findParentId(userGroupTree, id);
    if ((oldParentId || undefined) !== (newParentId || undefined)) {
      // a new parent hands its grants to the members: confirm first
      const confirmed = await new Promise<boolean>(resolve => {
        Modal.confirm({
          title: '移动用户组',
          content: moveGroupWarning(
            newParentId ? findGroup(userGroupTree, newParentId)?.name : '',
          ),
          onOk: () => resolve(true),
          onCancel: () => resolve(false),
        });
      });
      if (!confirmed) {
        getUserGroup();
        return;
      }
    }
    await patchApiProV1AuthGroupMove({
      id,
      kb_id,
      parent_id: newParentId,
      prev_id,
      next_id,
    }).finally(getUserGroup);
  };

  const handleSync = () => {
    Modal.confirm({
      title: '同步组织架构和成员',
      content: '确定要同步组织架构和成员吗？',
      onOk: async () => {
        setSyncLoading(true);
        await postApiProV1AuthGroupSync({
          kb_id,
          source_type: sourceType as 'dingtalk',
        })
          .then(() => {
            message.success('同步成功');
            getUserGroup();
            getAuth();
          })
          .finally(() => {
            setSyncLoading(false);
          });
      },
    });
  };

  return (
    <SettingCardItem title='用户组'>
      <Box
        sx={{
          border: '1px dashed',
          borderColor: 'divider',
          borderRadius: '10px',
          p: 1,
          maxHeight: 400,
          overflow: 'auto',
        }}
      >
        <GroupTree
          data={userGroupTree.filter(it => !it.sync_id)}
          onMove={handleMove}
          onDelete={onDeleteUserGroup}
          onClickMembers={item => {
            setUserGroupModalData({
              id: item.id,
              name: item.name,
              auth_ids: item.auth_ids,
              sync_id: item.sync_id,
            });
            setUserGroupModalOpen(true);
            setUserGroupModalType('edit');
          }}
          onEdit={(item, type) => {
            setUserGroupModalData({
              id: item.id,
              name: item.name,
              auth_ids: item.auth_ids,
              sync_id: item.sync_id,
            });
            setUserGroupModalOpen(true);
            setUserGroupModalType(type);
          }}
        />
        {/* organization sync is not implemented yet: synced groups (none
            until then) are listed read-only, without the sync button */}
        {(isFeatureImplemented('authGroupSync') ||
          userGroupTree.some(it => it.sync_id)) && (
          <GroupTree
            data={userGroupTree.filter(it => it.sync_id)}
            sync
            onSync={
              isFeatureImplemented('authGroupSync') ? handleSync : undefined
            }
            sourceType={sourceType}
            onClickMembers={item => {
              setUserGroupModalData({
                id: item.id,
                name: item.name,
                auth_ids: item.auth_ids,
                sync_id: item.sync_id,
              });
            }}
          />
        )}
      </Box>
      <UserGroupModal
        open={userGroupModalOpen}
        onCancel={() => {
          setUserGroupModalOpen(false);
          setUserGroupModalData(undefined);
        }}
        onOk={() => {
          getUserGroup();
          setUserGroupModalOpen(false);
          setUserGroupModalData(undefined);
        }}
        userList={memberList}
        data={userGroupModalData}
        type={userGroupModalType}
      />
    </SettingCardItem>
  );
};

export default UserGroup;
