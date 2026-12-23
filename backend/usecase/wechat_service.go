package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/pkg/bot"
	"github.com/chaitin/panda-wiki/pkg/bot/wechat_service"
	"github.com/chaitin/panda-wiki/repo/pg"
)

type WechatServiceUsecase struct {
	logger      *log.Logger
	AppUsecase  *AppUsecase
	authRepo    *pg.AuthRepo
	chatUsecase *ChatUsecase
	weRepo      *pg.WechatRepository
	files       InternalFiles
}

// wechatFileURLTTL: the logo is fetched right after its address was made
const wechatFileURLTTL = 5 * time.Minute

func NewWechatUsecase(logger *log.Logger, AppUsecase *AppUsecase, chatUsecase *ChatUsecase, weRepo *pg.WechatRepository, authRepo *pg.AuthRepo, files InternalFiles) *WechatServiceUsecase {
	return &WechatServiceUsecase{
		logger:      logger.WithModule("usecase.wechatUsecase"),
		AppUsecase:  AppUsecase,
		chatUsecase: chatUsecase,
		weRepo:      weRepo,
		authRepo:    authRepo,
		files:       files,
	}
}

func (u *WechatServiceUsecase) VerifyUrlWechatService(ctx context.Context, signature, timestamp, nonce, echoStr string,
	WechatServiceConf *wechat_service.WechatServiceConfig) ([]byte, error) {
	body, err := WechatServiceConf.VerifyUrlWechatService(signature, timestamp, nonce, echoStr)
	if err != nil {
		u.logger.Error("WechatServiceConf verify url failed", log.Error(err))
		return nil, err
	}
	return body, nil
}

func (u *WechatServiceUsecase) WechatService(ctx context.Context, msg *wechat_service.WeixinUserAskMsg, kbID string, WechatServiceConfig *wechat_service.WechatServiceConfig) error {
	getQA := u.getQAFunc(kbID, domain.AppTypeWechatServiceBot)
	WechatServiceConfig.WeRepo = u.weRepo

	err := WechatServiceConfig.Wechat(msg, getQA, u.AppUsecase.GetWebAppCopyright(ctx, kbID))
	if err != nil {
		u.logger.Error("WechatServiceConf wechat failed", log.Error(err))
		return err
	}
	return nil
}

func (u *WechatServiceUsecase) NewWechatServiceConfig(ctx context.Context, kbID string, appInfo *domain.AppDetailResp) (*wechat_service.WechatServiceConfig, error) {
	conf, err := wechat_service.NewWechatServiceConfig(
		ctx,
		u.logger,
		kbID,
		appInfo.Settings.WeChatServiceCorpID,
		appInfo.Settings.WeChatServiceToken,
		appInfo.Settings.WeChatServiceEncodingAESKey,
		appInfo.Settings.WeChatServiceSecret,
		appInfo.Settings.WechatServiceLogo,
		appInfo.Settings.WechatServiceContainKeywords,
		appInfo.Settings.WechatServiceEqualKeywords,
	)
	if err != nil {
		return nil, err
	}
	if u.AppUsecase != nil && u.AppUsecase.config != nil {
		conf.StaticFileBaseURL = u.AppUsecase.config.S3.InternalBaseURL
		conf.StaticFileURL = func(path string) string {
			fileURL, err := u.files.InternalFileURL(ctx, kbID, path, wechatFileURLTTL)
			if err != nil {
				u.logger.Warn("get address of wechat service logo failed", log.String("kb_id", kbID), log.Error(err))
				// without a signature: a protected file is then refused and
				// the default picture used
				return u.AppUsecase.config.StaticFileInternalURL(strings.TrimPrefix(path, "/static-file/"))
			}
			return fileURL
		}
	}
	return conf, nil
}

func (u *WechatServiceUsecase) getQAFunc(kbID string, appType domain.AppType) bot.GetQAFun {
	return func(ctx context.Context, msg string, info domain.ConversationInfo, ConversationID string) (chan string, error) {
		// the knowledge base's own bot identity (0: none, open documents
		// only); ChatUsecase.Chat resolves the same identity again
		authID, err := u.authRepo.GetKBBotAuthID(ctx, kbID, domain.AppTypeWechatServiceBot.ToSourceType())
		if err != nil {
			u.logger.Error("get auth failed", log.Error(err))
			return nil, err
		}
		info.UserInfo.AuthUserID = authID

		eventCh, err := u.chatUsecase.Chat(ctx, &domain.ChatRequest{
			Message:        msg,
			KBID:           kbID,
			AppType:        appType,
			RemoteIP:       "",
			ConversationID: ConversationID,
			Info:           info,
		})
		if err != nil {
			return nil, err
		}
		contentCh := make(chan string, 10)
		go func() {
			defer close(contentCh)
			for event := range eventCh {
				if event.Type == "done" || event.Type == "error" {
					break
				}
				if event.Type == "data" {
					contentCh <- event.Content
				}
			}
		}()
		return contentCh, nil
	}
}
