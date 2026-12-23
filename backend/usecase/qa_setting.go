package usecase

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/repo/pg"
)

// QASettingUsecase reads and saves the question answering settings of a
// knowledge base: the block words and the prompts.
type QASettingUsecase struct {
	kbRepo        *pg.KnowledgeBaseRepository
	blockWordRepo *pg.BlockWordRepo
	promptRepo    *pg.PromptRepo
	logger        *log.Logger
}

func NewQASettingUsecase(kbRepo *pg.KnowledgeBaseRepository, blockWordRepo *pg.BlockWordRepo, promptRepo *pg.PromptRepo, logger *log.Logger) *QASettingUsecase {
	return &QASettingUsecase{
		kbRepo:        kbRepo,
		blockWordRepo: blockWordRepo,
		promptRepo:    promptRepo,
		logger:        logger.WithModule("usecase.qa_setting"),
	}
}

// GetBlockWords returns the stored word list, never nil.
func (u *QASettingUsecase) GetBlockWords(ctx context.Context, kbID string) ([]string, error) {
	words, err := u.blockWordRepo.GetBlockWords(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if words == nil {
		words = []string{}
	}
	return words, nil
}

// SaveBlockWords replaces the word list (see domain.NormalizeBlockWords) and
// returns what was stored. Nothing left clears the list.
func (u *QASettingUsecase) SaveBlockWords(ctx context.Context, kbID string, in []string) ([]string, error) {
	words, err := domain.NormalizeBlockWords(in)
	if err != nil {
		return nil, err
	}
	if err := u.checkKB(ctx, kbID); err != nil {
		return nil, err
	}
	if err := u.blockWordRepo.SaveBlockWords(ctx, kbID, words); err != nil {
		return nil, err
	}
	u.logger.Info("block words saved", log.String("kb_id", kbID), log.Int("words", len(words)))
	return words, nil
}

// checkKB: a system administrator passes the permission check for any id,
// a setting is only stored for a knowledge base that exists.
func (u *QASettingUsecase) checkKB(ctx context.Context, kbID string) error {
	if _, err := u.kbRepo.GetKnowledgeBaseByID(ctx, kbID); err != nil {
		return fmt.Errorf("get knowledge base: %w", err)
	}
	return nil
}

// GetPrompt returns the prompts in use, with the built-in text where there
// is no custom one.
func (u *QASettingUsecase) GetPrompt(ctx context.Context, kbID string) (*domain.Prompt, error) {
	prompt, err := u.promptRepo.GetPrompt(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prompt.Content) == "" {
		prompt.Content = strings.TrimSpace(domain.SystemDefaultPrompt)
	}
	if strings.TrimSpace(prompt.SummaryContent) == "" {
		prompt.SummaryContent = domain.SystemDefaultSummaryPrompt
	}
	return prompt, nil
}

// customPrompt returns the text to store for a prompt: "" (the built-in one
// applies, also when it changes with a later version) for an empty text or
// the built-in text itself.
func customPrompt(name, content, builtIn string, maxLength int) (string, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || trimmed == strings.TrimSpace(builtIn) {
		return "", nil
	}
	if n := utf8.RuneCountInString(content); n > maxLength {
		return "", &domain.QASettingError{Message: fmt.Sprintf("%s提示词有 %d 个字，最多 %d 个字", name, n, maxLength)}
	}
	return content, nil
}

// SavePrompt replaces the prompts and returns them as GetPrompt does. A
// question answering prompt that would not render is refused, also while
// the switches are used instead of it: it takes effect when they are turned
// off.
func (u *QASettingUsecase) SavePrompt(ctx context.Context, req *domain.UpdatePromptReq) (*domain.Prompt, error) {
	content, err := customPrompt("智能问答", req.Content, domain.SystemDefaultPrompt, domain.MaxSystemPromptLength)
	if err != nil {
		return nil, err
	}
	if content != "" {
		if err := domain.CheckSystemPrompt(content); err != nil {
			return nil, err
		}
	}
	summary, err := customPrompt("智能摘要", req.SummaryContent, domain.SystemDefaultSummaryPrompt, domain.MaxSummaryPromptLength)
	if err != nil {
		return nil, err
	}
	if err := u.checkKB(ctx, req.KBID); err != nil {
		return nil, err
	}

	prompt := domain.DefaultPromptSetting()
	prompt.Content, prompt.SummaryContent, prompt.EnablePreset = content, summary, req.EnablePreset
	for _, f := range []struct {
		to   *bool
		from *bool
	}{
		{&prompt.EnablePresetAutoLanguage, req.EnablePresetAutoLanguage},
		{&prompt.EnablePresetGeneralInfo, req.EnablePresetGeneralInfo},
		{&prompt.EnablePresetReference, req.EnablePresetReference},
	} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	if err := u.promptRepo.SavePrompt(ctx, req.KBID, &prompt); err != nil {
		return nil, err
	}
	u.logger.Info("prompts saved", log.String("kb_id", req.KBID), log.Any("custom", content != ""), log.Any("custom_summary", summary != ""), log.Any("preset", req.EnablePreset))
	return u.GetPrompt(ctx, req.KBID)
}
