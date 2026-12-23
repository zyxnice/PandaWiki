package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	v1 "github.com/chaitin/panda-wiki/api/kb/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/cache"
	"github.com/chaitin/panda-wiki/repo/mq"
	"github.com/chaitin/panda-wiki/repo/pg"
	"github.com/chaitin/panda-wiki/store/rag"
)

type KnowledgeBaseUsecase struct {
	repo     *pg.KnowledgeBaseRepository
	nodeRepo *pg.NodeRepository
	navRepo  *pg.NavRepository
	ragRepo  *mq.RAGRepository
	userRepo *pg.UserRepository
	rag      rag.RAGService
	kbCache  *cache.KBRepo
	logger   *log.Logger
	config   *config.Config
}

func NewKnowledgeBaseUsecase(repo *pg.KnowledgeBaseRepository, nodeRepo *pg.NodeRepository, navRepo *pg.NavRepository, ragRepo *mq.RAGRepository, userRepo *pg.UserRepository, rag rag.RAGService, kbCache *cache.KBRepo, logger *log.Logger, config *config.Config) (*KnowledgeBaseUsecase, error) {
	u := &KnowledgeBaseUsecase{
		repo:     repo,
		nodeRepo: nodeRepo,
		navRepo:  navRepo,
		ragRepo:  ragRepo,
		userRepo: userRepo,
		rag:      rag,
		logger:   logger.WithModule("usecase.knowledge_base"),
		config:   config,
		kbCache:  kbCache,
	}
	return u, nil
}

func (u *KnowledgeBaseUsecase) CreateKnowledgeBase(ctx context.Context, req *domain.CreateKnowledgeBaseReq) (string, error) {
	// create kb in vector store
	datasetID, err := u.rag.CreateKnowledgeBase(ctx)
	if err != nil {
		return "", err
	}
	kbID := uuid.New().String()
	kb := &domain.KnowledgeBase{
		ID:        kbID,
		Name:      req.Name,
		DatasetID: datasetID,
		AccessSettings: domain.AccessSettings{
			Ports:      req.Ports,
			SSLPorts:   req.SSLPorts,
			PublicKey:  req.PublicKey,
			PrivateKey: req.PrivateKey,
			Hosts:      req.Hosts,
		},
	}

	if err := u.repo.CreateKnowledgeBase(ctx, req.MaxKB, kb); err != nil {
		return "", err
	}

	nav := &domain.Nav{
		ID:   uuid.New().String(),
		Name: req.Name,
		KbID: kbID,
	}
	if err := u.navRepo.Create(ctx, nav, nil); err != nil {
		return "", err
	}

	return kbID, nil
}

func (u *KnowledgeBaseUsecase) GetKnowledgeBaseList(ctx context.Context) ([]*domain.KnowledgeBaseListItem, error) {
	knowledgeBases, err := u.repo.GetKnowledgeBaseList(ctx)
	if err != nil {
		return nil, err
	}
	return knowledgeBases, nil
}

// GetKnowledgeBaseListByUserId returns the knowledge bases of the caller.
// Secrets are left out for everyone but system administrators (the settings
// page reads them from the detail, see GetKnowledgeBaseDetail).
func (u *KnowledgeBaseUsecase) GetKnowledgeBaseListByUserId(ctx context.Context) ([]*domain.KnowledgeBaseListItem, error) {
	knowledgeBases, err := u.repo.GetKnowledgeBaseListByUserId(ctx)
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.callerIsAdmin(ctx)
	if err != nil {
		return nil, err
	}
	for _, kb := range knowledgeBases {
		kb.AccessSettings.RedactSecrets(isAdmin, consts.UserKBPermissionNull)
	}
	return knowledgeBases, nil
}

// GetKnowledgeBaseDetail returns a knowledge base with the caller's
// permission on it and only the secrets the caller may read.
func (u *KnowledgeBaseUsecase) GetKnowledgeBaseDetail(ctx context.Context, kbID string) (*domain.KnowledgeBaseDetail, error) {
	kb, err := u.GetKnowledgeBase(ctx, kbID)
	if err != nil {
		return nil, err
	}
	perm, err := u.GetKnowledgeBasePerm(ctx, kbID)
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.callerIsAdmin(ctx)
	if err != nil {
		return nil, err
	}
	kb.AccessSettings.RedactSecrets(isAdmin, perm)
	return &domain.KnowledgeBaseDetail{
		ID:             kb.ID,
		Name:           kb.Name,
		DatasetID:      kb.DatasetID,
		Perm:           perm,
		AccessSettings: kb.AccessSettings,
		CreatedAt:      kb.CreatedAt,
		UpdatedAt:      kb.UpdatedAt,
	}, nil
}

// callerIsAdmin reports whether the admin-console caller is a system
// administrator; API tokens never are.
func (u *KnowledgeBaseUsecase) callerIsAdmin(ctx context.Context) (bool, error) {
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return false, fmt.Errorf("authInfo not found in context")
	}
	if authInfo.IsToken {
		return false, nil
	}
	user, err := u.userRepo.GetUser(ctx, authInfo.UserId)
	if err != nil {
		return false, fmt.Errorf("get caller: %w", err)
	}
	return user.Role == consts.UserRoleAdmin, nil
}

// UpdateKnowledgeBase changes the name and access settings. Callers other
// than system administrators (members with full control, API tokens) keep
// the stored network settings: domains, ports, certificate, trusted proxies
// and public URL decide how all knowledge bases are served, so a request
// that changes them fails with domain.ErrNetworkSettingsAdminOnly.
func (u *KnowledgeBaseUsecase) UpdateKnowledgeBase(ctx context.Context, req *domain.UpdateKnowledgeBaseReq) error {
	if req.AccessSettings != nil {
		isAdmin, err := u.callerIsAdmin(ctx)
		if err != nil {
			return err
		}
		if !isAdmin {
			stored, err := u.repo.GetKnowledgeBaseByID(ctx, req.ID)
			if err != nil {
				return err
			}
			merged, err := stored.AccessSettings.KeepNetworkSettings(*req.AccessSettings)
			if err != nil {
				return err
			}
			req.AccessSettings = &merged
		}
	}
	isChange, err := u.repo.UpdateKnowledgeBase(ctx, req)
	if err != nil {
		return err
	}

	if isChange {
		// visitors signed in under the old settings sign in again; other
		// knowledge bases are not affected
		if err := u.kbCache.ClearKBSessions(ctx, req.ID); err != nil {
			return err
		}
	}

	if err := u.kbCache.DeleteKB(ctx, req.ID); err != nil {
		return err
	}

	return nil
}

func (u *KnowledgeBaseUsecase) GetKnowledgeBase(ctx context.Context, kbID string) (*domain.KnowledgeBase, error) {
	kb, err := u.kbCache.GetKB(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if kb != nil {
		return kb, nil
	}
	kb, err = u.repo.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if err := u.kbCache.SetKB(ctx, kbID, kb); err != nil {
		return nil, err
	}
	return kb, nil
}

func (u *KnowledgeBaseUsecase) GetKnowledgeBasePerm(ctx context.Context, kbID string) (consts.UserKBPermission, error) {

	perm, err := u.repo.GetKBPermByUserId(ctx, kbID)
	if err != nil {
		return "", err
	}

	return perm, nil
}

func (u *KnowledgeBaseUsecase) DeleteKnowledgeBase(ctx context.Context, kbID string) error {
	if err := u.repo.DeleteKnowledgeBase(ctx, kbID); err != nil {
		return err
	}
	// delete vector store
	if err := u.rag.DeleteKnowledgeBase(ctx, kbID); err != nil {
		return err
	}
	if err := u.kbCache.DeleteKB(ctx, kbID); err != nil {
		return err
	}
	return nil
}

// CreateKBRelease publishes req.NodeIDs with a new release, or changes
// nothing and returns an error. Once the release is made it is on the site:
// that its documents cannot be sent to the retrieval index is not an error
// of the release, NodeUsecase.RequeueUnsentVersions sends them later.
func (u *KnowledgeBaseUsecase) CreateKBRelease(ctx context.Context, req *domain.CreateKBReleaseReq, userId string) (string, error) {
	release := &domain.KBRelease{
		ID:          uuid.New().String(),
		KBID:        req.KBID,
		Message:     req.Message,
		Tag:         req.Tag,
		PublisherId: userId,
	}
	versionIDs, err := u.repo.PublishRelease(ctx, release, req.NavIDs, req.NodeIDs)
	if err != nil {
		return "", fmt.Errorf("failed to create kb release: %w", err)
	}

	// async upsert vector content via mq, only after the commit: the consumer
	// must not index what is not released
	nodeContentVectorRequests := make([]*domain.NodeReleaseVectorRequest, 0, len(versionIDs))
	for _, versionID := range versionIDs {
		nodeContentVectorRequests = append(nodeContentVectorRequests, &domain.NodeReleaseVectorRequest{
			KBID:          req.KBID,
			NodeReleaseID: versionID,
			Action:        "upsert",
		})
	}
	if err := u.ragRepo.AsyncUpdateNodeReleaseVector(context.WithoutCancel(ctx), nodeContentVectorRequests); err != nil {
		u.logger.Error("send released documents to the retrieval index failed, the consumer sends them later",
			log.String("kb_id", req.KBID), log.String("release_id", release.ID), log.Int("documents", len(versionIDs)), log.Error(err))
	}

	return release.ID, nil
}

// ChangedSinceRelease tells whether the release req asks for would publish
// something that release releaseID, made for the same req, did not.
func (u *KnowledgeBaseUsecase) ChangedSinceRelease(ctx context.Context, releaseID string, req *domain.CreateKBReleaseReq) (bool, error) {
	return u.repo.ChangedSinceRelease(ctx, req.KBID, releaseID, req.NodeIDs, req.NavIDs)
}

func (u *KnowledgeBaseUsecase) GetKBReleaseList(ctx context.Context, req *domain.GetKBReleaseListReq) (*domain.GetKBReleaseListResp, error) {
	total, releases, err := u.repo.GetKBReleaseList(ctx, req.KBID, req.Offset(), req.Limit())
	if err != nil {
		return nil, err
	}

	return domain.NewPaginatedResult(releases, uint64(total)), nil
}

func (u *KnowledgeBaseUsecase) GetKBUserList(ctx context.Context, req v1.KBUserListReq) ([]v1.KBUserListItemResp, error) {
	users, err := u.repo.GetKBUserlist(ctx, req.KBId)
	if err != nil {
		return nil, err
	}

	return users, nil
}

func (u *KnowledgeBaseUsecase) KBUserInvite(ctx context.Context, req v1.KBUserInviteReq) error {
	user, err := u.userRepo.GetUser(ctx, req.UserId)
	if err != nil {
		return err
	}
	if user.Role == consts.UserRoleAdmin {
		return fmt.Errorf("knowledge base can not invite to admin user")
	}

	if err := u.repo.CreateKBUser(ctx, &domain.KBUsers{
		KBId:      req.KBId,
		UserId:    req.UserId,
		Perm:      req.Perm,
		CreatedAt: time.Now(),
	}); err != nil {
		return err
	}

	return nil
}

func (u *KnowledgeBaseUsecase) UpdateUserKB(ctx context.Context, req v1.KBUserUpdateReq) error {
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return fmt.Errorf("authInfo not found in context")
	}

	kbUser, err := u.repo.GetKBUser(ctx, req.KBId, req.UserId)
	if err != nil {
		return err
	}
	if authInfo.IsToken {
		if authInfo.KBId != req.KBId {
			return fmt.Errorf("invalid knowledge base token")
		}
		if authInfo.Permission != consts.UserKBPermissionFullControl {
			return fmt.Errorf("only admin can update user from knowledge base")
		}
	}
	if err := u.checkMemberChange(ctx, authInfo, kbUser); err != nil {
		return err
	}
	return u.repo.UpdateKBUserPerm(ctx, req.KBId, req.UserId, req.Perm)
}

func (u *KnowledgeBaseUsecase) KBUserDelete(ctx context.Context, req v1.KBUserDeleteReq) error {
	authInfo := domain.GetAuthInfoFromCtx(ctx)
	if authInfo == nil {
		return fmt.Errorf("authInfo not found in context")
	}

	kbUser, err := u.repo.GetKBUser(ctx, req.KBId, req.UserId)
	if err != nil {
		return err
	}
	if authInfo.IsToken {
		if authInfo.KBId != req.KBId {
			return fmt.Errorf("knowledge base can not delete user from knowledge base")
		}
		if authInfo.Permission != consts.UserKBPermissionFullControl {
			return fmt.Errorf("only admin can delete user from knowledge base")
		}
	}
	if err := u.checkMemberChange(ctx, authInfo, kbUser); err != nil {
		return err
	}
	if err := u.repo.DeleteKBUser(ctx, req.KBId, req.UserId); err != nil {
		return err
	}

	return nil
}

// checkMemberChange decides whether the caller may change or remove the
// member target. The route already requires full control of the knowledge
// base. System administrators may change every member; a member with full
// control (e.g. the head of a department) may change the other members, but
// not those who also have full control, including themselves: a knowledge
// base cannot be taken away from its owners by a peer. An API token is
// never a system administrator (whoever created it), and is held to the
// rule of a full-control member: not its creator, not full-control members.
func (u *KnowledgeBaseUsecase) checkMemberChange(ctx context.Context, caller *domain.CtxAuthInfo, target *domain.KBUsers) error {
	if !caller.IsToken {
		operator, err := u.userRepo.GetUser(ctx, caller.UserId)
		if err != nil {
			return err
		}
		if operator.Role == consts.UserRoleAdmin {
			return nil
		}
	}
	if target.UserId == caller.UserId || target.Perm == consts.UserKBPermissionFullControl {
		return domain.ErrKBMemberChangeDenied
	}
	return nil
}
