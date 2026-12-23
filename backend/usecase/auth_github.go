package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	shareV1 "github.com/chaitin/panda-wiki/api/share/v1"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/pkg/oauth"
)

// ErrGitHubNotEnabledForKB: the knowledge base is not protected by GitHub
// login (anymore).
var ErrGitHubNotEnabledForKB = errors.New("github login is not enabled for this knowledge base")

// checkKBUsesGitHub: the GitHub settings of a knowledge base stay stored when
// it changes to another login. Without this check any GitHub user could still
// get a session with them, and a knowledge base with a password lets every
// session of its own in.
func (u *AuthUsecase) checkKBUsesGitHub(ctx context.Context, kbID string) error {
	kb, err := u.kbRepo.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil {
		return fmt.Errorf("get knowledge base: %w", err)
	}
	s := kb.AccessSettings
	if s.IsForbidden || !s.EnterpriseAuth.Enabled || s.SourceType != consts.SourceTypeGitHub {
		return ErrGitHubNotEnabledForKB
	}
	return nil
}

func (u *AuthUsecase) getGitHubClient(ctx context.Context, kbId, redirectURI string) (*oauth.Client, error) {
	authConfig, err := u.AuthRepo.GetAuthConfig(ctx, kbId, consts.SourceTypeGitHub)
	if authConfig == nil || err != nil {
		return nil, err
	}

	authSetting := authConfig.AuthSetting

	return oauth.NewGithubClient(ctx, u.logger, authSetting.ClientID, authSetting.ClientSecret, redirectURI, authSetting.Proxy)
}

func (u *AuthUsecase) GenerateGitHubAuthUrl(ctx context.Context, req shareV1.AuthGitHubReq) (string, error) {
	if err := u.checkKBUsesGitHub(ctx, req.KbID); err != nil {
		return "", err
	}
	state, err := u.genState(ctx, StateInfo{
		KbId:        req.KbID,
		RedirectUrl: req.RedirectUrl,
	})
	if err != nil {
		return "", fmt.Errorf("gen state failed: %w", err)
	}

	githubClient, err := u.getGitHubClient(ctx, req.KbID, req.RedirectUrl)
	if err != nil {
		return "", fmt.Errorf("get githubClient failed: %w", err)
	}

	url := githubClient.GetAuthorizeURL(state)
	return url, nil
}

func (u *AuthUsecase) GitHubCallback(ctx context.Context, req shareV1.GitHubCallbackReq) (*domain.Auth, string, error) {

	statInfo, err := u.getStateInfo(ctx, req.State)
	if err != nil {
		return nil, "", err
	}
	// once more: the login may have been changed since it was started
	if err := u.checkKBUsesGitHub(ctx, statInfo.KbId); err != nil {
		return nil, "", err
	}

	githubClient, err := u.getGitHubClient(ctx, statInfo.KbId, statInfo.RedirectUrl)
	if err != nil {
		return nil, "", err
	}

	userInfo, err := githubClient.GetUserInfo(req.Code)
	if err != nil {
		return nil, "", err
	}

	if userInfo.ID == "" {
		// GitHub answered with an error (a used code, a rate limit): without
		// an id all these visitors would share one account
		return nil, "", errors.New("github did not return the user")
	}

	auth := &domain.Auth{
		UserInfo: domain.AuthUserInfo{
			Username:  userInfo.Name,
			AvatarUrl: userInfo.AvatarUrl,
			Email:     userInfo.Email,
		},
		KBID:       statInfo.KbId,
		UnionID:    userInfo.ID,
		SourceType: consts.SourceTypeGitHub,
	}

	auth, err = u.AuthRepo.GetOrCreateAuth(ctx, auth, consts.SourceTypeGitHub)
	if err != nil {
		return nil, "", fmt.Errorf("create auth failed: %w", err)
	}

	return auth, statInfo.RedirectUrl, err
}

func (u *AuthUsecase) getStateInfo(ctx context.Context, state string) (*StateInfo, error) {
	statInfoBytes, err := u.cache.Get(ctx, state).Result()
	if err != nil {
		return nil, err
	}
	if statInfoBytes == "" {
		return nil, fmt.Errorf("state info not found")
	}

	var statInfo StateInfo
	err = json.Unmarshal([]byte(statInfoBytes), &statInfo)
	if err != nil {
		return nil, err
	}

	return &statInfo, nil
}
