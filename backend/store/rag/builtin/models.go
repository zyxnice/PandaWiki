package builtin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	modelkitConsts "github.com/chaitin/ModelKit/v2/consts"
	modelkitDomain "github.com/chaitin/ModelKit/v2/domain"
	modelkit "github.com/chaitin/ModelKit/v2/usecase"
	"github.com/cloudwego/eino/components/embedding"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/chaitin/panda-wiki/utils"
)

const (
	modelTypeEmbedding = "embedding"
	modelTypeRerank    = "rerank"
	modelTypeChat      = "chat"
)

var ErrNoEmbeddingModel = errors.New("未配置向量模型，请先在系统设置里配置向量模型")

// Embedder turns texts into vectors.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	// Key identifies the vector space: two embedders with the same key
	// produce comparable vectors.
	Key() string
}

// Reranker scores documents against a query; higher is more relevant.
type Reranker interface {
	Rerank(ctx context.Context, query string, docs []string) ([]float64, error)
}

// ChatModel answers one prompt; used to rewrite follow-up questions.
type ChatModel interface {
	Complete(ctx context.Context, system, user string) (string, error)
}

// Models gives the engine the configured models.
type Models interface {
	Embedder(ctx context.Context) (Embedder, error)
	// Reranker returns nil when no rerank model is configured.
	Reranker(ctx context.Context) (Reranker, error)
	// Chat returns nil when no chat model is configured.
	Chat(ctx context.Context) (ChatModel, error)
	// Invalidate drops cached configuration after a change.
	Invalidate()
}

// EmbeddingKey is the vector-space identity of a model, the same fields
// ModelUsecase compares to decide that a rebuild is needed.
func EmbeddingKey(m *ModelRecord) string {
	return strings.Join([]string{m.Provider, m.Model, strings.TrimRight(m.BaseURL, "/"), m.APIVersion}, "|")
}

// storeModels reads the model configuration from the store (cached for a
// short time, because api and consumer both write it) and calls the
// providers through ModelKit.
type storeModels struct {
	store  Store
	kit    *modelkit.ModelKit
	ttl    time.Duration
	mu     sync.Mutex
	cached []ModelRecord
	at     time.Time
}

func NewStoreModels(store Store, logger *slog.Logger) Models {
	return &storeModels{store: store, kit: modelkit.NewModelKit(logger), ttl: 30 * time.Second}
}

func (m *storeModels) Invalidate() {
	m.mu.Lock()
	m.at = time.Time{}
	m.mu.Unlock()
}

func (m *storeModels) pick(ctx context.Context, typ string) (*ModelRecord, error) {
	r, err := m.choose(ctx, typ)
	if err != nil || r == nil {
		return r, err
	}
	// checked at use as well as when saved: the name may resolve
	// differently now
	if err := utils.CheckModelBaseURL(ctx, r.BaseURL); err != nil {
		return nil, fmt.Errorf("%s model: %w", typ, err)
	}
	return r, nil
}

func (m *storeModels) choose(ctx context.Context, typ string) (*ModelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.at) > m.ttl {
		list, err := m.store.ListModels(ctx)
		if err != nil {
			return nil, fmt.Errorf("load model config: %w", err)
		}
		m.cached, m.at = list, time.Now()
	}
	var found *ModelRecord
	for i := range m.cached {
		r := &m.cached[i]
		if r.Type != typ {
			continue
		}
		if found == nil || (r.IsDefault && !found.IsDefault) {
			found = r
		}
	}
	if found == nil {
		return nil, nil
	}
	cp := *found
	return &cp, nil
}

func metadata(r *ModelRecord) *modelkitDomain.ModelMetadata {
	return &modelkitDomain.ModelMetadata{
		Provider:   modelkitConsts.ParseModelProvider(r.Provider),
		ModelType:  modelkitConsts.ParseModelType(r.Type),
		ModelName:  r.Model,
		BaseURL:    r.BaseURL,
		APIKey:     r.APIKey,
		APIHeader:  r.APIHeader,
		APIVersion: r.APIVersion,
	}
}

func (m *storeModels) Embedder(ctx context.Context) (Embedder, error) {
	r, err := m.pick(ctx, modelTypeEmbedding)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, ErrNoEmbeddingModel
	}
	e, err := m.kit.GetEmbedder(ctx, metadata(r))
	if err != nil {
		return nil, fmt.Errorf("create embedder: %w", err)
	}
	return &kitEmbedder{kit: m.kit, e: e, key: EmbeddingKey(r)}, nil
}

func (m *storeModels) Reranker(ctx context.Context) (Reranker, error) {
	r, err := m.pick(ctx, modelTypeRerank)
	if err != nil || r == nil || !r.IsActive {
		return nil, err
	}
	rr, err := m.kit.GetReranker(ctx, metadata(r))
	if err != nil {
		return nil, fmt.Errorf("create reranker: %w", err)
	}
	return kitReranker{rr}, nil
}

func (m *storeModels) Chat(ctx context.Context) (ChatModel, error) {
	r, err := m.pick(ctx, modelTypeChat)
	if err != nil || r == nil {
		return nil, err
	}
	cm, err := m.kit.GetChatModel(ctx, metadata(r))
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return kitChat{cm}, nil
}

type kitEmbedder struct {
	kit *modelkit.ModelKit
	e   embedding.Embedder
	key string
}

func (k *kitEmbedder) Key() string { return k.key }

func (k *kitEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	resp, err := k.kit.UseEmbedder(ctx, k.e, texts)
	if err != nil {
		return nil, err
	}
	out := make([][]float32, len(texts))
	for _, item := range resp.Embeddings {
		if item.TextIndex < 0 || item.TextIndex >= len(texts) {
			return nil, fmt.Errorf("embedding response index %d out of range", item.TextIndex)
		}
		v := make([]float32, len(item.Embedding))
		for i, f := range item.Embedding {
			v[i] = float32(f)
		}
		out[item.TextIndex] = v
	}
	for i, v := range out {
		if v == nil {
			return nil, fmt.Errorf("embedding response is missing text %d", i)
		}
	}
	return out, nil
}

type kitReranker struct{ r modelkitDomain.Reranker }

func (k kitReranker) Rerank(ctx context.Context, query string, docs []string) ([]float64, error) {
	resp, err := k.r.Rerank(ctx, modelkitDomain.RerankRequest{Query: query, Documents: docs})
	if err != nil {
		return nil, err
	}
	scores := make([]float64, len(docs))
	for i := range scores {
		scores[i] = -1e9
	}
	for _, r := range resp.Results {
		if r.Index >= 0 && r.Index < len(docs) {
			scores[r.Index] = r.RelevanceScore
		}
	}
	return scores, nil
}

type kitChat struct {
	m model.BaseChatModel
}

func (k kitChat) Complete(ctx context.Context, system, user string) (string, error) {
	msg, err := k.m.Generate(ctx, []*schema.Message{schema.SystemMessage(system), schema.UserMessage(user)})
	if err != nil {
		return "", err
	}
	return msg.Content, nil
}
