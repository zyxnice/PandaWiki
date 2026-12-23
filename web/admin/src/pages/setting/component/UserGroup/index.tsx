import { useEffect, useState } from 'react';
import { SettingCardItem } from '../Common';
import { Modal, message } from '@ctzhian/ui';
import { Box } from '@mui/material';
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
import DeptSync from './DeptSync';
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

const boxSx = {
  border: '1px dashed',
  borderColor: 'divider',
  borderRadius: '10px',
  p: 1,
  maxHeight: 400,
  overflow: 'auto',
};

interface UserGroupProps {
  enabled: string;
  memberList: GithubComChaitinPandaWikiProApiAuthV1AuthItem[];
  /** the login chosen in the form, maybe not saved yet */
  sourceType: ConstsSourceType;
  /** WeCom login is saved and on: what the department sync needs */
  wecomSaved: boolean;
  getAuth: () => void;
}

const UserGroup = ({
  enabled,
  memberList,
  sourceType,
  wecomSaved,
  getAuth,
}: UserGroupProps) => {
  const { kb_id } = useAppSelector(state => state.config);
  const [userGroupModalOpen, setUserGroupModalOpen] = useState(false);
  const [userGroupModalType, setUserGroupModalType] = useState<'add' | 'edit'>(
    'add',
  );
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

  const syncedGroups = userGroupTree.filter(it => it.sync_id);
  const canSync =
    isFeatureImplemented('authGroupSync') &&
    sourceType === ConstsSourceType.SourceTypeWeCom;

  return (
    <>
      <SettingCardItem title='用户组'>
        <Box sx={boxSx}>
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
        </Box>
      </SettingCardItem>
      {/* synced groups are read-only: WeCom decides their names, levels and
          members */}
      {(canSync || syncedGroups.length > 0) && (
        <SettingCardItem title='企业微信部门'>
          {canSync && (
            <DeptSync
              // asks again once the login was saved, or the switch would
              // stay off limits until the page is loaded again
              key={`${kb_id}-${wecomSaved}`}
              kb_id={kb_id}
              onChanged={() => {
                getUserGroup();
                getAuth();
              }}
            />
          )}
          {syncedGroups.length > 0 && (
            <Box sx={boxSx}>
              <GroupTree data={syncedGroups} sync />
            </Box>
          )}
        </SettingCardItem>
      )}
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
    </>
  );
};

export default UserGroup;
