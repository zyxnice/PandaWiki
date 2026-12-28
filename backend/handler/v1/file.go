package v1

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/handler"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/middleware"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
	"github.com/chaitin/panda-wiki/utils"
)

type FileHandler struct {
	*handler.BaseHandler
	logger      *log.Logger
	auth        middleware.AuthMiddleware
	config      *config.Config
	fileUsecase *usecase.FileUsecase
	fileAccess  fileAccess
	// shareLinks lets outside visitors of a share link open the files of
	// what it shows; nil = none
	shareLinks *usecase.ShareLinkUsecase
}

func NewFileHandler(echo *echo.Echo, baseHandler *handler.BaseHandler, logger *log.Logger, auth middleware.AuthMiddleware, minioClient *s3.MinioClient, config *config.Config, fileUsecase *usecase.FileUsecase, fileAccess *usecase.FileAccessUsecase, shareLinks *usecase.ShareLinkUsecase) *FileHandler {
	h := &FileHandler{
		BaseHandler: baseHandler,
		logger:      logger.WithModule("handler.v1.file"),
		auth:        auth,
		config:      config,
		fileUsecase: fileUsecase,
		fileAccess:  fileAccess,
		shareLinks:  shareLinks,
	}
	group := echo.Group("/api/v1/file")
	// kb_id is optional: without it the file is stored under a random
	// prefix (images in the editor, icons in settings) for a caller who
	// edits documents of some knowledge base; with it the caller needs the
	// same permission as for editing documents of that knowledge base
	group.POST("/upload", h.Upload, h.auth.Authorize,
		h.auth.ValidateKBUserPermScope(consts.UserKBPermissionDocManage, middleware.KBScope{Field: middleware.KBFieldKBID, Multipart: true, Optional: true}))
	group.POST("/upload/url", h.UploadByUrl, h.auth.Authorize,
		h.auth.ValidateKBUserPermScope(consts.UserKBPermissionDocManage, middleware.KBScope{Field: middleware.KBFieldKBID, Optional: true}))
	group.POST("/upload/anydoc", h.UploadAnydoc)
	echo.GET("/static-file/*", h.StaticFile)
	echo.HEAD("/static-file/*", h.StaticFile)
	return h
}

// Upload
//
//	@Summary		Upload File
//	@Description	Upload File
//	@Tags			file
//	@Accept			multipart/form-data
//	@Param			file	formData	file	true	"File"
//	@Param			kb_id	formData	string	false	"Knowledge Base ID"
//	@Success		200		{object}	domain.ObjectUploadResp
//	@Router			/api/v1/file/upload [post]
func (h *FileHandler) Upload(c echo.Context) error {
	cxt := c.Request().Context()
	kbID := middleware.CheckedKBID(c)
	if kbID == "" {
		kbID = uuid.New().String()
	}
	file, err := c.FormFile("file")
	if err != nil {
		return h.NewResponseWithError(c, "failed to get file", err)
	}
	key, err := h.fileUsecase.UploadFile(cxt, kbID, file)
	if err != nil {
		return h.NewResponseWithError(c, "upload failed", err)
	}
	if err := h.registerUpload(c, key); err != nil {
		return h.NewResponseWithError(c, "upload failed", err)
	}

	return h.NewResponseWithData(c, domain.ObjectUploadResp{
		Key:      key,
		Filename: file.Filename,
	})
}

// registerUpload records who uploaded the file, and to which knowledge base
// if the request named one.
func (h *FileHandler) registerUpload(c echo.Context, key string) error {
	userID := ""
	if info := domain.GetAuthInfoFromCtx(c.Request().Context()); info != nil {
		userID = info.UserId
	}
	return h.fileAccess.RegisterUpload(c.Request().Context(), key, middleware.CheckedKBID(c), domain.FileOwnerUpload, domain.ConsoleUploader(userID))
}

// UploadByUrl
//
//	@Summary		Upload File By Url
//	@Description	Upload File By Url
//	@Tags			file
//	@Accept			json
//	@Produce		json
//	@Param			body	body		domain.UploadByUrlReq	true	"Request Body"
//	@Success		200		{object}	domain.Response{data=domain.ObjectUploadResp}
//	@Router			/api/v1/file/upload/url [post]
func (h *FileHandler) UploadByUrl(c echo.Context) error {
	ctx := c.Request().Context()

	var req domain.UploadByUrlReq
	if err := c.Bind(&req); err != nil {
		return h.NewResponseWithError(c, "invalid request parameters", err)
	}

	if err := c.Validate(req); err != nil {
		return h.NewResponseWithError(c, "validate request body failed", err)
	}

	kbID := middleware.CheckedKBID(c)
	if kbID == "" {
		kbID = uuid.New().String()
	}

	key, err := h.fileUsecase.UploadFileByUrl(ctx, kbID, req.Url)
	if err != nil {
		return h.NewResponseWithError(c, "upload failed", err)
	}
	if err := h.registerUpload(c, key); err != nil {
		return h.NewResponseWithError(c, "upload failed", err)
	}

	return h.NewResponseWithData(c, domain.ObjectUploadResp{
		Key: key,
	})
}

// UploadAnydoc
//
//	@Summary		Upload Anydoc File
//	@Description	Upload Anydoc File
//	@Tags			file
//	@Accept			multipart/form-data
//	@Param			file	formData	file	true	"File"
//	@Param			path	formData	string	true	"File Path"
//	@Success		200		{object}	domain.AnydocUploadResp
//	@Router			/api/v1/file/upload/anydoc [post]
func (h *FileHandler) UploadAnydoc(c echo.Context) error {
	token := c.QueryParam("token")
	if token == "" {
		token = c.Request().Header.Get("X-Upload-Token")
	}
	if !anydocUploadAllowed(&h.config.Crawler, h.config.SubnetPrefix, utils.GetClientIPFromRemoteAddr(c), token) {
		return c.JSON(http.StatusUnauthorized, domain.AnydocUploadResp{
			Code: 1,
			Err:  "invalid required",
		})
	}

	file, err := c.FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, domain.AnydocUploadResp{
			Code: 1,
			Err:  "invalid required",
		})
	}

	path := c.FormValue("path")
	if path == "" {
		return c.JSON(http.StatusBadRequest, domain.AnydocUploadResp{
			Code: 1,
			Err:  "invalid required",
		})
	}

	h.logger.Debug("AnydocUpload file", "path", path)
	key, err := h.fileUsecase.AnyDocUploadFile(c.Request().Context(), file, path)
	if err != nil {
		if errors.Is(err, usecase.ErrInvalidAnydocPath) {
			return c.JSON(http.StatusBadRequest, domain.AnydocUploadResp{
				Code: 1,
				Err:  "invalid path",
			})
		}
		return h.NewResponseWithError(c, "upload failed", err)
	}
	if err := h.fileAccess.RegisterUpload(c.Request().Context(), key, domain.FileKeyPrefix(key), domain.FileOwnerUpload, ""); err != nil {
		return h.NewResponseWithError(c, "upload failed", err)
	}
	url := fmt.Sprintf("/static-file/%s", key)
	h.logger.Debug("AnydocUpload file", "path", url)

	return c.JSON(http.StatusOK, domain.AnydocUploadResp{
		Code: 0,
		Data: url,
	})
}

// anydocUploadAllowed authorizes the crawler upload callback. A configured
// shared token or CIDR list replaces the legacy fixed crawler IP (<subnet>.17);
// either one matching is enough.
func anydocUploadAllowed(cfg *config.CrawlerConfig, subnetPrefix, clientIP, token string) bool {
	if cfg.UploadToken == "" && len(cfg.UploadAllowedCIDRs) == 0 {
		return clientIP == fmt.Sprintf("%s.17", subnetPrefix)
	}
	if cfg.UploadToken != "" && token != "" &&
		subtle.ConstantTimeCompare([]byte(cfg.UploadToken), []byte(token)) == 1 {
		return true
	}
	ip := net.ParseIP(clientIP)
	if ip == nil {
		return false
	}
	for _, cidr := range cfg.UploadAllowedCIDRs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			if single := net.ParseIP(cidr); single != nil && single.Equal(ip) {
				return true
			}
			continue
		}
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
