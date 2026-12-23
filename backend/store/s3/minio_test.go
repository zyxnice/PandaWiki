package s3

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/chaitin/panda-wiki/config"
)

func TestParseBucketLookup(t *testing.T) {
	cases := map[string]minio.BucketLookupType{
		"": minio.BucketLookupAuto, "auto": minio.BucketLookupAuto,
		"path": minio.BucketLookupPath, "DNS": minio.BucketLookupDNS, "virtual-hosted": minio.BucketLookupDNS,
	}
	for in, want := range cases {
		got, err := parseBucketLookup(in)
		if err != nil || got != want {
			t.Errorf("parseBucketLookup(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseBucketLookup("bogus"); err == nil {
		t.Error("expected error for invalid lookup")
	}
}

func TestBucketNameAndPolicy(t *testing.T) {
	if got := BucketName(&config.S3Config{}); got != "static-file" {
		t.Errorf("default bucket = %q", got)
	}
	if got := BucketName(&config.S3Config{Bucket: "wiki"}); got != "wiki" {
		t.Errorf("bucket = %q", got)
	}
	if p := PublicReadPolicy("wiki"); !strings.Contains(p, `"arn:aws:s3:::wiki/*"`) {
		t.Errorf("policy does not target bucket: %s", p)
	}
}

// External mode must not touch the bucket (no create, no policy), so building
// the client against an unreachable endpoint succeeds without network access.
func TestNewMinioClientExternalSkipsBucketSetup(t *testing.T) {
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: "127.0.0.1:1", AccessKey: "ak", SecretKey: "sk",
		Region: "cn-hangzhou", Bucket: "wiki", External: true,
	}}
	c, err := NewMinioClient(cfg)
	if err != nil {
		t.Fatalf("NewMinioClient: %v", err)
	}
	if c.Bucket() != "wiki" || !c.External() {
		t.Errorf("bucket=%q external=%v", c.Bucket(), c.External())
	}
}

// OSS requires virtual-hosted style over HTTPS: <bucket>.<endpoint>/<key>.
func TestPresignVirtualHostedHTTPS(t *testing.T) {
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: "oss-cn-hangzhou-internal.aliyuncs.com", AccessKey: "ak", SecretKey: "sk",
		Region: "cn-hangzhou", Bucket: "example-wiki", UseSSL: true, BucketLookup: "dns", External: true,
	}}
	c, err := NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, err := c.Presign(context.Background(), http.MethodGet, c.Bucket(), "kb/图片 1.png", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "example-wiki.oss-cn-hangzhou-internal.aliyuncs.com" {
		t.Errorf("unexpected presigned URL %s", u)
	}
	if u.Path != "/kb/图片 1.png" {
		t.Errorf("path = %q", u.Path)
	}
	if !strings.Contains(u.Query().Get("X-Amz-Credential"), "/cn-hangzhou/s3/") || u.Query().Get("X-Amz-Signature") == "" {
		t.Errorf("unexpected signature params %s", u.RawQuery)
	}
}

func TestPresignPathStyleHTTP(t *testing.T) {
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: "panda-wiki-minio:9000", AccessKey: "ak", SecretKey: "sk",
		Region: "us-east-1", External: true, BucketLookup: "path",
	}}
	c, err := NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, err := c.Presign(context.Background(), http.MethodGet, c.Bucket(), "kb/a.png", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "http" || u.Host != "panda-wiki-minio:9000" || u.Path != "/static-file/kb/a.png" {
		t.Errorf("unexpected presigned URL %s", u)
	}
}

func TestIsBundledMinIO(t *testing.T) {
	for ep, want := range map[string]bool{
		"panda-wiki-minio:9000": true, "panda-wiki-minio": true, "169.254.15.12:9000": true,
		"10.0.0.12:9000": false, "s3.oss-cn-hangzhou-internal.aliyuncs.com": false, "127.0.0.1:9000": false,
	} {
		if got := IsBundledMinIO(ep, ""); got != want {
			t.Errorf("IsBundledMinIO(%q) = %v, want %v", ep, got, want)
		}
	}
	if !IsBundledMinIO("10.0.0.12:9000", "10.0.0") {
		t.Error("custom SUBNET_PREFIX .12 should count as bundled")
	}
}

type recordedRequest struct {
	method, path string
	header       http.Header
}

// fakeS3 answers HEAD bucket with 404 (bucket missing), HEAD object by the
// status in objectStatus, and records every request.
func fakeS3(t *testing.T, objectStatus int) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, recordedRequest{r.Method, r.URL.Path, r.Header.Clone()})
		switch {
		case r.Method == http.MethodHead && strings.Count(strings.Trim(r.URL.Path, "/"), "/") == 0:
			w.WriteHeader(http.StatusNotFound) // bucket does not exist
		case r.Method == http.MethodHead:
			w.Header().Set("ETag", `"e"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.WriteHeader(objectStatus)
		case r.Method == http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("ETag", `"e"`)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestNonBundledEndpointNeverGetsPublicBucket(t *testing.T) {
	srv, reqs := fakeS3(t, http.StatusOK)
	host := strings.TrimPrefix(srv.URL, "http://")
	cfg := &config.Config{S3: config.S3Config{Endpoint: host, AccessKey: "ak", SecretKey: "sk", Region: "us-east-1", BucketLookup: "path"}}
	if _, err := NewMinioClient(cfg); err == nil || !strings.Contains(err.Error(), "S3_EXTERNAL") {
		t.Fatalf("expected refusal, got %v", err)
	}
	for _, r := range *reqs {
		if r.method == http.MethodPut {
			t.Fatalf("must not create bucket or set policy, saw %s %s", r.method, r.path)
		}
	}
	// explicit opt-in keeps the legacy behaviour for self-hosted MinIO
	cfg.S3.AllowPublicPolicy = true
	if _, err := NewMinioClient(cfg); err != nil {
		t.Fatalf("opt-in should create the bucket: %v", err)
	}
}

func newExternalTestClient(t *testing.T, srvURL string, md5 bool) *MinioClient {
	t.Helper()
	cfg := &config.Config{S3: config.S3Config{
		Endpoint: strings.TrimPrefix(srvURL, "http://"), AccessKey: "ak", SecretKey: "sk",
		Region: "us-east-1", Bucket: "wiki", BucketLookup: "path", External: true, SendContentMD5: md5,
	}}
	c, err := NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPutObjectSendContentMD5(t *testing.T) {
	for _, md5 := range []bool{false, true} {
		srv, reqs := fakeS3(t, http.StatusOK)
		c := newExternalTestClient(t, srv.URL, md5)
		if _, err := c.PutObject(context.Background(), c.Bucket(), "kb/a.txt", strings.NewReader("hello"), 5, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
		last := (*reqs)[len(*reqs)-1]
		if got := last.header.Get("Content-Md5") != ""; got != md5 {
			t.Errorf("SendContentMD5=%v: Content-Md5 present=%v (headers %v)", md5, got, last.header)
		}
	}
}

func TestObjectExists(t *testing.T) {
	for status, want := range map[int]bool{http.StatusOK: true, http.StatusNotFound: false} {
		srv, _ := fakeS3(t, status)
		c := newExternalTestClient(t, srv.URL, false)
		got, err := c.ObjectExists(context.Background(), "kb/a.png")
		if err != nil || got != want {
			t.Errorf("status %d: exists=%v err=%v, want %v", status, got, err, want)
		}
	}
	srv, _ := fakeS3(t, http.StatusForbidden)
	c := newExternalTestClient(t, srv.URL, false)
	if _, err := c.ObjectExists(context.Background(), "kb/a.png"); err == nil {
		t.Error("403 must be reported as an error, not as missing")
	}
}
