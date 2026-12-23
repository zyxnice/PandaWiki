//go:build integration

// Integration test against a real S3 server (MinIO). Run with:
//
//	PW_IT_S3_ENDPOINT=127.0.0.1:9000 PW_IT_S3_ACCESS_KEY=... PW_IT_S3_SECRET_KEY=... \
//	PW_IT_S3_VHOST_ENDPOINT=s3.localtest.me:9000 \
//	go test -tags integration ./handler/v1 -run Integration -v
//
// PW_IT_S3_VHOST_ENDPOINT must be the server's MINIO_DOMAIN with wildcard DNS
// to the server, so <bucket>.<domain> exercises virtual-hosted addressing (as OSS requires).
package v1

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
	"github.com/chaitin/panda-wiki/log"
	repopg "github.com/chaitin/panda-wiki/repo/pg"
	storepg "github.com/chaitin/panda-wiki/store/pg"
	"github.com/chaitin/panda-wiki/store/s3"
	"github.com/chaitin/panda-wiki/usecase"
)

func itEnv(t *testing.T, k string) string {
	v := os.Getenv(k)
	if v == "" {
		t.Skipf("%s not set", k)
	}
	return v
}

// stubSettingRepo returns a SystemSettingRepo whose queries return an empty
// denied-extension list without a database.
func stubSettingRepo(t *testing.T, logger *log.Logger) *repopg.SystemSettingRepo {
	db, err := gorm.Open(postgres.Open("host=localhost dbname=unused"), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		tx.Statement.Dest.(*domain.SystemSetting).Value = []byte(`{}`)
		tx.RowsAffected = 1
	}); err != nil {
		t.Fatal(err)
	}
	return repopg.NewSystemSettingRepo(&storepg.DB{DB: db}, logger)
}

func pngFileHeader(t *testing.T) (*multipart.FileHeader, []byte) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, _ := w.CreateFormFile("file", "logo.png")
	_, _ = part.Write(img.Bytes())
	_ = w.Close()
	form, err := multipart.NewReader(&body, w.Boundary()).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	return form.File["file"][0], img.Bytes()
}

func anonymousGet(t *testing.T, rawURL string) int {
	resp, err := http.Get(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// uploadAndServe uploads through FileUsecase.UploadImageFile (the real upload
// path) and reads it back through the /static-file/* API proxy.
func uploadAndServe(t *testing.T, cfg *config.Config) (*s3.MinioClient, string) {
	logger := &log.Logger{Logger: slog.Default()}
	client, err := s3.NewMinioClient(cfg)
	if err != nil {
		t.Fatalf("NewMinioClient: %v", err)
	}
	fu := usecase.NewFileUsecase(logger, client, cfg, stubSettingRepo(t, logger), nil)
	fh, want := pngFileHeader(t)
	key, err := fu.UploadImageFile(context.Background(), "kb-it", fh)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	h := &FileHandler{logger: logger, config: cfg, fileUsecase: fu, fileAccess: &stubFileAccess{decision: usecase.FileDecision{Allowed: true}}}
	e := echo.New()
	e.GET("/static-file/*", h.StaticFile)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static-file/"+key, nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatalf("proxy GET status=%d len=%d", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type=%q", ct)
	}
	if _, err := png.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil {
		t.Fatalf("served bytes are not a decodable image: %v", err)
	}
	t.Logf("uploaded %s and served %d bytes of image/png through /static-file proxy", key, rec.Body.Len())
	return client, key
}

func TestIntegrationLegacyBundledMinIO(t *testing.T) {
	endpoint := itEnv(t, "PW_IT_S3_ENDPOINT")
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: endpoint, AccessKey: itEnv(t, "PW_IT_S3_ACCESS_KEY"), SecretKey: itEnv(t, "PW_IT_S3_SECRET_KEY"),
		Bucket: "static-file", BucketLookup: "auto",
		// 127.0.0.1 is not the bundled panda-wiki-minio host: opt in explicitly
		AllowPublicPolicy: true,
	}}
	_, key := uploadAndServe(t, cfg)
	// legacy behaviour kept: bucket auto-created with public read
	if code := anonymousGet(t, "http://"+endpoint+"/static-file/"+key); code != http.StatusOK {
		t.Fatalf("legacy bucket should stay public-read, anonymous GET = %d", code)
	}
}

func testExternalPrivate(t *testing.T, endpoint, lookup string) {
	ak, sk := itEnv(t, "PW_IT_S3_ACCESS_KEY"), itEnv(t, "PW_IT_S3_SECRET_KEY")
	bucket := "pw-it-private-" + lookup
	// operator pre-creates a private bucket (as with OSS)
	admin, err := minio.New(os.Getenv("PW_IT_S3_ENDPOINT"), &minio.Options{Creds: s3Creds(ak, sk), Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ok, _ := admin.BucketExists(ctx, bucket); !ok {
		if err := admin.MakeBucket(ctx, bucket, minio.MakeBucketOptions{Region: "us-east-1"}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: endpoint, AccessKey: ak, SecretKey: sk, Region: "us-east-1",
		Bucket: bucket, BucketLookup: lookup, External: true,
	}}
	client, key := uploadAndServe(t, cfg)
	if pol, err := admin.GetBucketPolicy(ctx, bucket); err != nil || pol != "" {
		t.Fatalf("external bucket must not get a policy: %q %v", pol, err)
	}
	signed, err := client.Presign(ctx, http.MethodGet, bucket, key, 60e9, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("presigned URL host=%s path=%s", signed.Host, signed.Path)
	if lookup == "dns" && signed.Host != bucket+"."+endpoint {
		t.Fatalf("expected virtual-hosted URL, got %s", signed)
	}
	unsigned := *signed
	unsigned.RawQuery = ""
	if code := anonymousGet(t, unsigned.String()); code != http.StatusForbidden {
		t.Fatalf("external bucket must stay private, anonymous GET = %d", code)
	}
	resp, err := http.Get(signed.String())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(b) == 0 {
		t.Fatalf("presigned GET = %d", resp.StatusCode)
	}
}

func TestIntegrationExternalPrivatePathStyle(t *testing.T) {
	testExternalPrivate(t, itEnv(t, "PW_IT_S3_ENDPOINT"), "path")
}

func TestIntegrationExternalPrivateVirtualHosted(t *testing.T) {
	testExternalPrivate(t, itEnv(t, "PW_IT_S3_VHOST_ENDPOINT"), "dns")
}

func s3Creds(ak, sk string) *credentials.Credentials {
	return credentials.NewStaticV4(ak, sk, "")
}

type itKBLookup struct{}

func (itKBLookup) GetKnowledgeBaseByID(_ context.Context, id string) (*domain.KnowledgeBase, error) {
	return &domain.KnowledgeBase{ID: id}, nil
}

// The crawler callback never overwrites an existing object.
func TestIntegrationAnydocUploadNeverOverwrites(t *testing.T) {
	ak, sk := itEnv(t, "PW_IT_S3_ACCESS_KEY"), itEnv(t, "PW_IT_S3_SECRET_KEY")
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: itEnv(t, "PW_IT_S3_ENDPOINT"), AccessKey: ak, SecretKey: sk, Region: "us-east-1",
		Bucket: "pw-it-private-path", BucketLookup: "path", External: true,
	}}
	logger := &log.Logger{Logger: slog.Default()}
	client, err := s3.NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fu := usecase.NewFileUsecase(logger, client, cfg, stubSettingRepo(t, logger), nil)
	usecase.SetKnowledgeBaseLookupForTest(fu, itKBLookup{})
	path := "/3f2504e0-4f89-11d3-9a0c-0305e82c3301/image/" + time.Now().Format("150405.000000") + ".png"
	upload := func(content string) {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, _ := w.CreateFormFile("file", "a.png")
		_, _ = part.Write([]byte(content))
		_ = w.Close()
		form, err := multipart.NewReader(&body, w.Boundary()).ReadForm(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fu.AnyDocUploadFile(context.Background(), form.File["file"][0], path); err != nil {
			t.Fatal(err)
		}
	}
	upload("first")
	upload("second-attempt-to-overwrite")
	obj, err := client.GetObject(context.Background(), client.Bucket(), strings.TrimPrefix(path, "/"), minio.GetObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(obj)
	if string(b) != "first" {
		t.Fatalf("object was overwritten: %q", b)
	}
}

// >16MiB forces a multipart upload; with SendContentMD5 parts carry Content-MD5
// instead of x-amz-checksum-* (the switch to use if OSS rejects CRC headers).
func TestIntegrationMultipartWithContentMD5(t *testing.T) {
	ak, sk := itEnv(t, "PW_IT_S3_ACCESS_KEY"), itEnv(t, "PW_IT_S3_SECRET_KEY")
	for _, md5 := range []bool{false, true} {
		cfg := &config.Config{S3: config.S3Config{
			Endpoint: itEnv(t, "PW_IT_S3_VHOST_ENDPOINT"), AccessKey: ak, SecretKey: sk, Region: "us-east-1",
			Bucket: "pw-it-private-dns", BucketLookup: "dns", External: true, SendContentMD5: md5,
		}}
		client, err := s3.NewMinioClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte("0123456789abcdef"), 17*1024*1024/16)
		key := "kb-it/big-" + strconv.FormatBool(md5) + ".bin"
		if _, err := client.PutObject(context.Background(), client.Bucket(), key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{}); err != nil {
			t.Fatalf("multipart upload (md5=%v): %v", md5, err)
		}
		st, err := client.StatObject(context.Background(), client.Bucket(), key, minio.StatObjectOptions{})
		if err != nil || st.Size != int64(len(data)) || !strings.Contains(st.ETag, "-") {
			t.Fatalf("expected multipart object of %d bytes, got %+v %v", len(data), st, err)
		}
	}
}
