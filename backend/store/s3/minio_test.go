package s3

import (
	"context"
	"net/http"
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
		Region: "cn-hangzhou", Bucket: "meiquc-wiki", UseSSL: true, BucketLookup: "dns", External: true,
	}}
	c, err := NewMinioClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, err := c.Presign(context.Background(), http.MethodGet, c.Bucket(), "kb/图片 1.png", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "meiquc-wiki.oss-cn-hangzhou-internal.aliyuncs.com" {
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
