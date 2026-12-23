package usecase

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/ipdb"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// DocumentFeedbackUsecase handles what readers report about documents.
type DocumentFeedbackUsecase struct {
	repo     *pg.DocumentFeedbackRepository
	nodeRepo *pg.NodeRepository
	authRepo *pg.AuthRepo
	ipRepo   *ipdb.IPAddressRepo
	access   *ShareAccessUsecase
	logger   *log.Logger
}

func NewDocumentFeedbackUsecase(repo *pg.DocumentFeedbackRepository, nodeRepo *pg.NodeRepository, authRepo *pg.AuthRepo, ipRepo *ipdb.IPAddressRepo, access *ShareAccessUsecase, logger *log.Logger) *DocumentFeedbackUsecase {
	return &DocumentFeedbackUsecase{
		repo:     repo,
		nodeRepo: nodeRepo,
		authRepo: authRepo,
		ipRepo:   ipRepo,
		access:   access,
		logger:   logger.WithModule("usecase.document_feedback"),
	}
}

// CreateDocumentFeedback saves a visitor's feedback on a published document
// of kbID that the visitor may open; for any other id it returns
// gorm.ErrRecordNotFound.
func (u *DocumentFeedbackUsecase) CreateDocumentFeedback(ctx context.Context, kbID string, visitor domain.ShareVisitor, remoteIP string, req *domain.ShareDocumentFeedbackReq) error {
	ok, err := u.access.CanOpen(ctx, kbID, visitor, req.NodeID)
	if err != nil {
		return err
	}
	if !ok {
		return gorm.ErrRecordNotFound
	}
	names, err := u.nodeRepo.GetNodeNameByNodeIDs(ctx, kbID, []string{req.NodeID})
	if err != nil {
		return err
	}
	return u.repo.CreateDocumentFeedback(ctx, &domain.DocumentFeedback{
		KbID:                 kbID,
		NodeID:               req.NodeID,
		Content:              req.Content,
		CorrectionSuggestion: req.CorrectionSuggestion,
		Info: domain.DocumentFeedbackInfo{
			AuthUserID: visitor.AuthID,
			RemoteIP:   remoteIP,
			NodeName:   names[req.NodeID],
		},
		CreatedAt: time.Now(),
	})
}

// ListDocumentFeedbacks returns one page of feedback with the readers'
// names and where they wrote from.
func (u *DocumentFeedbackUsecase) ListDocumentFeedbacks(ctx context.Context, req *domain.DocumentFeedbackListReq) (*domain.PaginatedResult[[]*domain.DocumentFeedbackListItem], error) {
	items, total, err := u.repo.ListDocumentFeedbacks(ctx, req)
	if err != nil {
		return nil, err
	}
	authIDs := make([]uint, 0, len(items))
	for _, item := range items {
		if item.Info.AuthUserID != 0 {
			authIDs = append(authIDs, item.Info.AuthUserID)
		}
	}
	auths, err := u.authRepo.GetAuthUserinfoByIDs(ctx, authIDs)
	if err != nil {
		u.logger.Error("get user info failed", log.Error(err))
	}
	for _, item := range items {
		if auth, ok := auths[item.Info.AuthUserID]; ok {
			item.Info.UserName = auth.AuthUserInfo.Username
			item.Info.Avatar = auth.AuthUserInfo.AvatarUrl
			item.Info.Email = auth.AuthUserInfo.Email
		}
		if item.NodeDeleted {
			item.NodeName = item.Info.NodeName
		}
		if item.IPAddress, err = u.ipRepo.GetIPAddress(ctx, item.Info.RemoteIP); err != nil {
			u.logger.Error("get ip address failed", log.Error(err), log.String("ip", item.Info.RemoteIP))
		}
	}
	return domain.NewPaginatedResult(items, uint64(total)), nil
}

// DeleteDocumentFeedbacks: see domain.DocumentFeedbackDeleteReq.
func (u *DocumentFeedbackUsecase) DeleteDocumentFeedbacks(ctx context.Context, req *domain.DocumentFeedbackDeleteReq) error {
	return u.repo.DeleteDocumentFeedbacks(ctx, req.KbID, req.IDs)
}
