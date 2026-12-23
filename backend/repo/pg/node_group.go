package pg

import (
	"context"

	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
)

// Node permission rows link a node and a user group; both belong to a
// knowledge base. Writes refuse groups of another knowledge base and every
// read joins both sides on the same kb_id, so a row linking two knowledge
// bases (written before this check) grants nothing.
const nodeGroupSameKBJoin = "JOIN nodes ON nodes.id = node_auth_groups.node_id " +
	"JOIN auth_groups ON auth_groups.id = node_auth_groups.auth_group_id AND auth_groups.kb_id = nodes.kb_id"

// authGroupsInKBTx returns domain.ErrInvalidAuthGroup unless every non-zero
// id is a user group of kbID (0 is skipped by the writers).
func authGroupsInKBTx(tx *gorm.DB, kbID string, ids []int) error {
	want := lo.Uniq(lo.Filter(ids, func(id int, _ int) bool { return id != 0 }))
	if len(want) == 0 {
		return nil
	}
	var n int64
	if err := tx.Model(&domain.AuthGroup{}).Where("kb_id = ? AND id IN ?", kbID, want).Count(&n).Error; err != nil {
		return err
	}
	if n != int64(len(want)) {
		return domain.ErrInvalidAuthGroup
	}
	return nil
}

// ValidateAuthGroups returns domain.ErrInvalidAuthGroup unless every
// non-zero id is a user group of kbID.
func (r *NodeRepository) ValidateAuthGroups(ctx context.Context, kbID string, ids []int) error {
	return authGroupsInKBTx(r.db.WithContext(ctx), kbID, ids)
}

func (r *NodeRepository) GetNodeGroupsByGroupIdsPerm(ctx context.Context, authGroupIds []uint, perm consts.NodePermName) ([]domain.NodeAuthGroup, error) {
	nodeGroups := make([]domain.NodeAuthGroup, 0)

	if err := r.db.WithContext(ctx).
		Model(&domain.NodeAuthGroup{}).
		Select("node_auth_groups.*").
		Joins(nodeGroupSameKBJoin).
		Where("node_auth_groups.auth_group_id in (?) and node_auth_groups.perm = ?", authGroupIds, perm).Find(&nodeGroups).Error; err != nil {
		return nil, err
	}
	return nodeGroups, nil
}

// GetNodeAuthGroupIdsByNodeId returns who may ask about the node: nil when
// its answerable level is open (everyone), the granted groups of the
// knowledge base when partial (none = nobody), and an empty list (nobody)
// when closed, empty or unknown.
func (r *NodeRepository) GetNodeAuthGroupIdsByNodeId(ctx context.Context, nodeId string, perm consts.NodePermName) ([]int, error) {

	node, err := r.GetNodeByID(ctx, nodeId)
	if err != nil {
		return nil, err
	}
	switch node.Permissions.Answerable {
	case consts.NodeAccessPermOpen:
		return nil, nil
	case consts.NodeAccessPermPartial:
		authGroupIds := make([]int, 0)

		if err := r.db.WithContext(ctx).
			Model(&domain.NodeAuthGroup{}).
			Joins(nodeGroupSameKBJoin).
			Where(r.db.JSONText("nodes.permissions", "answerable")+" = ?", consts.NodeAccessPermPartial).
			Where("node_auth_groups.node_id = ? and node_auth_groups.perm = ?", nodeId, perm).
			Pluck("node_auth_groups.auth_group_id", &authGroupIds).Error; err != nil {
			return nil, err
		}
		return authGroupIds, nil

	}
	// closed, empty or unknown: nobody
	return make([]int, 0), nil
}
