package usecase

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	v1 "github.com/chaitin/panda-wiki/api/crawler/v1"
	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/consts"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/mq"
	"github.com/chaitin/panda-wiki/pkg/anydoc"
	"github.com/chaitin/panda-wiki/store/cache"
)

// A parse result and an export task belong to the knowledge base they were
// started for: export only uses a parse of the same knowledge base, and a
// task's result is returned only to callers with access to its knowledge
// base. The records live in Redis for crawlerScopeTTL (the admin polls an
// import for at most 30 minutes).
const crawlerScopeTTL = 24 * time.Hour

var (
	ErrCrawlerParseNotFound = errors.New("crawler parse result not found for this knowledge base, parse again")
	ErrCrawlerTaskNotFound  = errors.New("crawler task not found")
)

func crawlerParseKey(id, kbID string) string { return "crawler:parse:" + kbID + ":" + id }
func crawlerTaskKey(taskID string) string    { return "crawler:task:" + taskID }

type CrawlerUsecase struct {
	config       *config.Config
	logger       *log.Logger
	anydocClient *anydoc.Client
	httpClient   *http.Client
	cache        *cache.Cache
	files        InternalFiles
}

func NewCrawlerUsecase(logger *log.Logger, mqConsumer mq.MQConsumer, cache *cache.Cache, config *config.Config, files InternalFiles) (*CrawlerUsecase, error) {
	anydocClient, err := anydoc.NewClient(logger, mqConsumer, anydoc.Options{
		CrawlerBaseURL: config.Crawler.BaseURL,
		UploadURL:      config.Crawler.UploadURL,
		UploadToken:    config.Crawler.UploadToken,
	})
	if err != nil {
		return nil, err
	}
	return &CrawlerUsecase{
		config:       config,
		logger:       logger,
		anydocClient: anydocClient,
		cache:        cache,
		files:        files,
		httpClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
			},
		},
	}, nil
}

func (u *CrawlerUsecase) ParseUrl(ctx context.Context, req *v1.CrawlerParseReq) (*v1.CrawlerParseResp, error) {
	// The parse id is always generated here (never taken from the request),
	// so a parse of one knowledge base cannot reuse another one's id.
	id := uuid.New().String()

	// 文件类型的解析会先走上传接口
	if req.CrawlerSource.Type() == consts.CrawlerSourceTypeFile {
		// the crawler fetches the file without a login: where files are
		// protected its address carries a signature, as long-lived as the
		// parse it belongs to
		fileURL, err := u.files.InternalFileURL(ctx, req.KbID, req.Key, crawlerScopeTTL)
		if err != nil {
			return nil, err
		}
		req.Key = fileURL
	}
	resp, err := u.parse(ctx, id, req)
	if err != nil {
		return nil, redactCrawlerError(err)
	}
	docs := []anydoc.Child{resp.Docs}
	redactDocs(docs)
	resp.Docs = docs[0]
	return resp, nil
}

// redactDocs masks the signature in titles the crawler made from the
// file's address: a title ends up in the document tree.
func redactDocs(docs []anydoc.Child) {
	for i := range docs {
		docs[i].Value.Title = domain.RedactFileSignatures(docs[i].Value.Title)
		docs[i].Value.Summary = domain.RedactFileSignatures(docs[i].Value.Summary)
		redactDocs(docs[i].Children)
	}
}

// redactCrawlerError masks the signature in what the crawler reports (it
// may name the address it failed to read); errors go to the log.
func redactCrawlerError(err error) error {
	if msg := domain.RedactFileSignatures(err.Error()); msg != err.Error() {
		return errors.New(msg)
	}
	return err
}

func (u *CrawlerUsecase) parse(ctx context.Context, id string, req *v1.CrawlerParseReq) (*v1.CrawlerParseResp, error) {
	var (
		docs *anydoc.ListDocResponse
		err  error
	)
	switch req.CrawlerSource {

	case consts.CrawlerSourceFeishu:
		docs, err = u.anydocClient.FeishuListDocs(ctx, id, req.FeishuSetting.AppID, req.FeishuSetting.AppSecret, req.FeishuSetting.UserAccessToken, req.FeishuSetting.SpaceId)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceDingtalk:
		docs, err = u.anydocClient.DingtalkListDocs(ctx, id, req.DingtalkSetting)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceUrl, consts.CrawlerSourceFile:
		docs, err = u.anydocClient.GetUrlList(ctx, req.Key, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceConfluence:
		docs, err = u.anydocClient.ConfluenceListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}
	case consts.CrawlerSourceEpub:
		docs, err = u.anydocClient.EpubpListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}
	case consts.CrawlerSourceMindoc:
		docs, err = u.anydocClient.MindocListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}
	case consts.CrawlerSourceWikijs:
		docs, err = u.anydocClient.WikijsListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceSiyuan:
		docs, err = u.anydocClient.SiyuanListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceYuque:
		docs, err = u.anydocClient.YuqueListDocs(ctx, req.Key, req.Filename, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceSitemap:
		docs, err = u.anydocClient.SitemapListDocs(ctx, req.Key, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceRSS:
		docs, err = u.anydocClient.RssListDocs(ctx, req.Key, id)
		if err != nil {
			return nil, err
		}

	case consts.CrawlerSourceNotion:
		docs, err = u.anydocClient.NotionListDocs(ctx, req.Key, id)
		if err != nil {
			return nil, err
		}

	default:
		return nil, fmt.Errorf("parse type %s is not supported", req.CrawlerSource)
	}

	if err := u.cache.Set(ctx, crawlerParseKey(id, req.KbID), "1", crawlerScopeTTL).Err(); err != nil {
		return nil, fmt.Errorf("record crawler parse: %w", err)
	}
	result := &v1.CrawlerParseResp{
		ID:   id,
		Docs: docs.Data.Docs,
	}

	return result, nil
}

func (u *CrawlerUsecase) ExportDoc(ctx context.Context, req *v1.CrawlerExportReq) (*v1.CrawlerExportResp, error) {
	n, err := u.cache.Exists(ctx, crawlerParseKey(req.ID, req.KbID)).Result()
	if err != nil {
		return nil, fmt.Errorf("check crawler parse: %w", err)
	}
	if n == 0 {
		return nil, ErrCrawlerParseNotFound
	}
	var taskId string
	if req.SpaceId != "" {
		urlExportRes, err := u.anydocClient.FeishuExportDoc(ctx, req.ID, req.DocID, req.FileType, req.SpaceId, req.KbID)
		if err != nil {
			return nil, redactCrawlerError(err)
		}
		taskId = urlExportRes.Data
	} else {
		urlExportRes, err := u.anydocClient.UrlExport(ctx, req.ID, req.DocID, req.KbID)
		if err != nil {
			return nil, redactCrawlerError(err)
		}
		taskId = urlExportRes.Data
	}

	if err := u.cache.Set(ctx, crawlerTaskKey(taskId), req.KbID, crawlerScopeTTL).Err(); err != nil {
		return nil, fmt.Errorf("record crawler task: %w", err)
	}
	return &v1.CrawlerExportResp{
		TaskId: taskId,
	}, nil
}

// TaskKBIDs returns the distinct knowledge bases the tasks were started
// for; ErrCrawlerTaskNotFound if any task is unknown (or expired).
func (u *CrawlerUsecase) TaskKBIDs(ctx context.Context, taskIDs []string) ([]string, error) {
	var kbIDs []string
	for _, id := range taskIDs {
		kbID, err := u.cache.Get(ctx, crawlerTaskKey(id)).Result()
		if errors.Is(err, redis.Nil) || (err == nil && kbID == "") {
			return nil, ErrCrawlerTaskNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("look up crawler task: %w", err)
		}
		if !slices.Contains(kbIDs, kbID) {
			kbIDs = append(kbIDs, kbID)
		}
	}
	return kbIDs, nil
}

func (u *CrawlerUsecase) ScrapeGetResult(ctx context.Context, taskId string) (*v1.CrawlerResultResp, error) {
	taskRes, err := u.anydocClient.TaskList(ctx, []string{taskId})
	if err != nil {
		return nil, redactCrawlerError(err)
	}
	if err := u.checkMissingTasks([]string{taskId}, taskRes.Data); err != nil {
		return nil, err
	}
	// use the entry of the requested task only, never just the first one
	i := slices.IndexFunc(taskRes.Data, func(d anydoc.TaskItem) bool { return d.TaskId == taskId })
	if i < 0 {
		return nil, fmt.Errorf("crawler returned no result for task %s", taskId)
	}
	task := taskRes.Data[i]
	switch task.Status {
	case anydoc.StatusPending, anydoc.StatusInProgress:
		return &v1.CrawlerResultResp{
			Status: consts.CrawlerStatusPending,
		}, nil

	case anydoc.StatusFailed:
		return &v1.CrawlerResultResp{
			Status: consts.CrawlerStatusFailed,
		}, redactCrawlerError(fmt.Errorf("file crawl failed: %s", task.Err))

	case anydoc.StatusCompleted:
		fileBytes, err := u.anydocClient.DownloadDoc(ctx, task.Markdown)
		if err != nil {
			return nil, err
		}
		return &v1.CrawlerResultResp{
			Status:  consts.CrawlerStatusCompleted,
			Content: domain.RedactFileSignatures(string(fileBytes)),
		}, nil

	default:
		return nil, fmt.Errorf("unsupported task status : %s", task.Status)
	}
}

// ScrapeGetResults returns the results of the requested tasks only: entries
// the crawler returns for other tasks are neither downloaded nor returned.
// If any requested task is missing from the crawler's answer, nothing is
// downloaded and an error is returned (like ScrapeGetResult).
func (u *CrawlerUsecase) ScrapeGetResults(ctx context.Context, taskIds []string) (*v1.CrawlerResultsResp, error) {
	taskRes, err := u.anydocClient.TaskList(ctx, taskIds)
	if err != nil {
		return nil, redactCrawlerError(err)
	}
	if err := u.checkMissingTasks(taskIds, taskRes.Data); err != nil {
		return nil, err
	}

	list := make([]v1.CrawlerResultItem, 0)
	status := consts.CrawlerStatusCompleted
	seen := make(map[string]bool, len(taskIds))
	for _, data := range taskRes.Data {
		if !slices.Contains(taskIds, data.TaskId) || seen[data.TaskId] {
			continue
		}
		seen[data.TaskId] = true
		if slices.Contains([]anydoc.Status{anydoc.StatusPending, anydoc.StatusInProgress}, data.Status) {
			status = consts.CrawlerStatusPending
		}

		fileBytes, err := u.anydocClient.DownloadDoc(ctx, data.Markdown)
		if err != nil {
			return nil, err
		}
		list = append(list, v1.CrawlerResultItem{
			TaskId:  data.TaskId,
			Status:  consts.CrawlerStatus(data.Status),
			Content: domain.RedactFileSignatures(string(fileBytes)),
		})
	}

	return &v1.CrawlerResultsResp{
		Status: status,
		List:   list,
	}, nil
}

// Limits for task ids written to logs and errors.
const (
	logTaskIDsMax   = 20
	logTaskIDMaxLen = 64
)

// checkMissingTasks returns an error if a requested task id (duplicates
// count once) is not in the crawler's answer, and logs the missing ids
// together with the ids the crawler did return, so a different id format
// on the crawler side is visible. Only ids are logged, never contents,
// download paths or credentials.
func (u *CrawlerUsecase) checkMissingTasks(requested []string, data []anydoc.TaskItem) error {
	returned := make([]string, 0, len(data))
	for _, d := range data {
		if !slices.Contains(returned, d.TaskId) {
			returned = append(returned, d.TaskId)
		}
	}
	var missing []string
	for _, id := range requested {
		if !slices.Contains(returned, id) && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	u.logger.Warn("crawler returned no result for requested tasks",
		log.String("missing", truncateTaskIDs(missing)),
		log.String("returned", truncateTaskIDs(returned)),
		log.Int("returned_count", len(returned)))
	return fmt.Errorf("crawler returned no result for task %s", truncateTaskIDs(missing))
}

// truncateTaskIDs joins at most logTaskIDsMax ids, each cut to
// logTaskIDMaxLen characters, noting how many were left out.
func truncateTaskIDs(ids []string) string {
	shown := make([]string, 0, min(len(ids), logTaskIDsMax))
	for i, id := range ids {
		if i == logTaskIDsMax {
			break
		}
		if r := []rune(id); len(r) > logTaskIDMaxLen {
			id = string(r[:logTaskIDMaxLen]) + "..."
		}
		shown = append(shown, fmt.Sprintf("%q", id))
	}
	out := "[" + strings.Join(shown, " ") + "]"
	if n := len(ids) - len(shown); n > 0 {
		out += fmt.Sprintf(" (+%d more)", n)
	}
	return out
}
