package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/ipdb"
	"github.com/chaitin/panda-wiki/repo/pg"
)

type CommentUsecase struct {
	access      *ShareAccessUsecase
	logger      *log.Logger
	CommentRepo *pg.CommentRepository
	NodeRepo    *pg.NodeRepository
	ipRepo      *ipdb.IPAddressRepo
	authRepo    *pg.AuthRepo
}

func NewCommentUsecase(commentRepo *pg.CommentRepository, logger *log.Logger,
	nodeRepo *pg.NodeRepository, ipRepo *ipdb.IPAddressRepo, authRepo *pg.AuthRepo, access *ShareAccessUsecase) *CommentUsecase {
	return &CommentUsecase{
		access:      access,
		logger:      logger.WithModule("usecase.comment"),
		CommentRepo: commentRepo,
		NodeRepo:    nodeRepo,
		ipRepo:      ipRepo,
		authRepo:    authRepo,
	}
}

// canComment reports whether the visitor may read and write the comments
// of nodeID: the node must be a published node of kbID that the visitor may
// open.
func (u *CommentUsecase) canComment(ctx context.Context, kbID, nodeID string, authID uint) error {
	ok, err := u.access.CanOpen(ctx, kbID, domain.ShareVisitor{AuthID: authID}, nodeID)
	if err != nil {
		return err
	}
	if !ok {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// checkReply returns domain.ErrInvalidCommentParent unless the comments a
// reply names (parent_id, root_id; both optional) are comments readers see
// on the same document.
func (u *CommentUsecase) checkReply(ctx context.Context, kbID string, req *domain.CommentReq) error {
	ids := lo.Uniq(lo.Compact([]string{req.ParentID, req.RootID}))
	if len(ids) == 0 {
		return nil
	}
	n, err := u.CommentRepo.CountAcceptedComments(ctx, kbID, req.NodeID, ids)
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return domain.ErrInvalidCommentParent
	}
	return nil
}

// CreateComment saves a comment of a signed-in visitor (userID: enterprise
// login user, 0 without one) on a node of KbID that the visitor may open.
// fileKeys are the pictures among commentReq.PicUrls that readers may open
// (FileAccessUsecase.ClaimVisitorFiles).
func (u *CommentUsecase) CreateComment(ctx context.Context, commentReq *domain.CommentReq, KbID string, remoteIP string,
	status domain.CommentStatus, userID uint, fileKeys ...string) (string, error) {
	// the node id comes from the request: it must be a node of the
	// knowledge base of the X-KB-ID header that the visitor may open
	if err := u.canComment(ctx, KbID, commentReq.NodeID, userID); err != nil {
		return "", err
	}
	if err := u.checkReply(ctx, KbID, commentReq); err != nil {
		return "", err
	}

	// 构造结构体给下方数据库进行插入
	CommentID, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	CommentStr := CommentID.String()

	err = u.CommentRepo.CreateComment(ctx, &domain.Comment{
		ID:      CommentStr,
		PicUrls: commentReq.PicUrls,
		NodeID:  commentReq.NodeID,
		Info: domain.CommentInfo{
			UserName:   commentReq.UserName,
			RemoteIP:   remoteIP,
			AuthUserID: userID, // default = 0. have no auth info
		},
		ParentID:  commentReq.ParentID,
		RootID:    commentReq.RootID,
		Content:   commentReq.Content,
		CreatedAt: time.Now(),
		KbID:      KbID,
		Status:    status,
	}, fileKeys...)
	if err != nil {
		return "", err
	}

	// success
	return CommentStr, nil
}

// GetCommentListByNodeID returns the comments of a node of kbID that the
// visitor (authID: enterprise login user, 0 without one) may open.
func (u *CommentUsecase) GetCommentListByNodeID(ctx context.Context, kbID, nodeID string, authID uint) (*domain.PaginatedResult[[]*domain.ShareCommentListItem], error) {
	if err := u.canComment(ctx, kbID, nodeID, authID); err != nil {
		return nil, err
	}
	comments, total, err := u.CommentRepo.GetCommentList(ctx, kbID, nodeID)
	if err != nil {
		return nil, err
	}
	// get auth userinfo --> auth_user_id is not 0
	authIDs := make([]uint, 0, len(comments))
	for _, comment := range comments {
		if comment.Info.AuthUserID != 0 {
			authIDs = append(authIDs, comment.Info.AuthUserID)
		}
	}
	// get user info according authIDs
	authMap, err := u.authRepo.GetAuthUserinfoByIDs(ctx, authIDs)
	if err != nil {
		u.logger.Error("get user info failed", log.Error(err))
	}

	// get ip address
	ipAddressMap := make(map[string]*domain.IPAddress)
	lo.Map(comments, func(comment *domain.ShareCommentListItem, _ int) *domain.ShareCommentListItem {
		// readers get the author's name and masked address, not the
		// author's user id and email
		authUserID := comment.Info.AuthUserID
		comment.Info.AuthUserID = 0
		comment.Info.Email = ""
		remoteIP := comment.Info.RemoteIP
		comment.Info.RemoteIP = maskIP(remoteIP)
		if _, ok := ipAddressMap[remoteIP]; !ok {
			ipAddress, err := u.ipRepo.GetIPAddress(ctx, remoteIP)
			if err != nil {
				u.logger.Error("get ip address failed", log.Error(err), log.String("ip", remoteIP))
				return comment
			}
			ipAddressMap[remoteIP] = ipAddress
			comment.IPAddress = ipAddress
			comment.IPAddress.IP = maskIP(comment.IPAddress.IP)
		} else {
			comment.IPAddress = ipAddressMap[remoteIP]
		}
		if _, ok := authMap[authUserID]; ok { // moderate userinfo
			comment.Info.UserName = authMap[authUserID].AuthUserInfo.Username
			comment.Info.Avatar = authMap[authUserID].AuthUserInfo.AvatarUrl
		}
		return comment
	})
	// success
	return domain.NewPaginatedResult(comments, uint64(total)), nil
}

func (u *CommentUsecase) GetCommentListByKbID(ctx context.Context, req *domain.CommentListReq, edition consts.LicenseEdition) (*domain.PaginatedResult[[]*domain.CommentListItem], error) {
	comments, total, err := u.CommentRepo.GetCommentListByKbID(ctx, req, edition)
	if err != nil {
		return nil, err
	}
	// get auth userinfo --> auth_user_id is not 0
	authIDs := make([]uint, 0, len(comments))
	for _, comment := range comments {
		if comment.Info.AuthUserID != 0 {
			authIDs = append(authIDs, comment.Info.AuthUserID)
		}
	}
	// get user info according authIDs
	authMap, err := u.authRepo.GetAuthUserinfoByIDs(ctx, authIDs)
	if err != nil {
		u.logger.Error("get user info failed", log.Error(err))
	}
	// get ip address
	ipAddressMap := make(map[string]*domain.IPAddress)
	lo.Map(comments, func(comment *domain.CommentListItem, _ int) *domain.CommentListItem {
		if _, ok := ipAddressMap[comment.Info.RemoteIP]; !ok {
			ipAddress, err := u.ipRepo.GetIPAddress(ctx, comment.Info.RemoteIP)
			if err != nil {
				u.logger.Error("get ip address failed", log.Error(err), log.String("ip", comment.Info.RemoteIP))
				return comment
			}
			ipAddressMap[comment.Info.RemoteIP] = ipAddress
			comment.IPAddress = ipAddress
		} else {
			comment.IPAddress = ipAddressMap[comment.Info.RemoteIP]
		}
		if _, ok := authMap[comment.Info.AuthUserID]; ok { // moderate userinfo
			comment.Info.UserName = authMap[comment.Info.AuthUserID].AuthUserInfo.Username
			comment.Info.Avatar = authMap[comment.Info.AuthUserID].AuthUserInfo.AvatarUrl
			comment.Info.Email = authMap[comment.Info.AuthUserID].AuthUserInfo.Email
		}
		return comment
	})

	return domain.NewPaginatedResult(comments, uint64(total)), nil
}

func (u *CommentUsecase) CommentDelete(ctx context.Context, req *domain.CommentDeleteReq) error {
	err := u.CommentRepo.CommentDelete(ctx, req.KBID, req.IDS)
	if err != nil {
		return err
	}
	return nil
}

// ModerateComments approves or rejects comments; see
// domain.CommentModerateListReq.
func (u *CommentUsecase) ModerateComments(ctx context.Context, req *domain.CommentModerateListReq) error {
	return u.CommentRepo.ModerateComments(ctx, req.KbID, req.IDs, req.Status)
}

func maskIP(ip string) string {
	if ip == "" {
		return ""
	}
	// 处理 IPv4 地址 (格式: a.b.c.d)
	if strings.Contains(ip, ".") {
		parts := strings.Split(ip, ".")
		if len(parts) != 4 { // 非标准IPv4格式直接返回原值
			return ""
		}
		return parts[0] + ".*.*." + parts[3]
	}
	// 处理 IPv6 地址 (标准格式包含冒号)
	if strings.Contains(ip, ":") {
		return ""
	}

	return ""
}
