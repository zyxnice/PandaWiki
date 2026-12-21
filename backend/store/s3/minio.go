package s3

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/domain"
)

type MinioClient struct {
	*minio.Client
	config *config.Config
	bucket string
}

// NewMinioOptions builds the minio-go client options from config.
func NewMinioOptions(cfg *config.S3Config) (*minio.Options, error) {
	lookup, err := parseBucketLookup(cfg.BucketLookup)
	if err != nil {
		return nil, err
	}
	return &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       cfg.UseSSL,
		Region:       cfg.Region,
		BucketLookup: lookup,
	}, nil
}

func parseBucketLookup(v string) (minio.BucketLookupType, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto":
		return minio.BucketLookupAuto, nil
	case "path":
		return minio.BucketLookupPath, nil
	case "dns", "virtual", "virtual-hosted", "virtual_host":
		return minio.BucketLookupDNS, nil
	default:
		return minio.BucketLookupAuto, fmt.Errorf("invalid s3 bucket_lookup %q: want auto, path or dns", v)
	}
}

// BucketName returns the configured bucket, defaulting to "static-file".
func BucketName(cfg *config.S3Config) string {
	if cfg.Bucket != "" {
		return cfg.Bucket
	}
	return domain.Bucket
}

// PublicReadPolicy is the bucket policy applied to the bundled MinIO bucket.
func PublicReadPolicy(bucket string) string {
	return fmt.Sprintf(`{
			"Version": "2012-10-17",
			"Statement": [
				{
					"Action": ["s3:GetObject"],
					"Effect": "Allow",
					"Principal": "*",
					"Resource": ["arn:aws:s3:::%s/*"],
					"Sid": "PublicRead"
				}
			]
		}`, bucket)
}

func NewMinioClient(config *config.Config) (*MinioClient, error) {
	opts, err := NewMinioOptions(&config.S3)
	if err != nil {
		return nil, err
	}
	minioClient, err := minio.New(config.S3.Endpoint, opts)
	if err != nil {
		return nil, err
	}
	bucket := BucketName(&config.S3)
	c := &MinioClient{Client: minioClient, config: config, bucket: bucket}
	// An external bucket (e.g. Aliyun OSS) is provisioned and secured by the
	// operator: never create it and never make it public.
	if config.S3.External {
		return c, nil
	}
	// check bucket
	exists, err := minioClient.BucketExists(context.Background(), bucket)
	if err != nil {
		return nil, err
	}
	if !exists {
		region := config.S3.Region
		if region == "" {
			region = "us-east-1"
		}
		err = minioClient.MakeBucket(context.Background(), bucket, minio.MakeBucketOptions{
			Region: region,
		})
		if err != nil {
			return nil, fmt.Errorf("make bucket: %w", err)
		}
		err = minioClient.SetBucketPolicy(context.Background(), bucket, PublicReadPolicy(bucket))
		if err != nil {
			return nil, fmt.Errorf("set bucket policy: %w", err)
		}
	}
	return c, nil
}

// Bucket returns the bucket objects are stored in.
func (c *MinioClient) Bucket() string {
	return c.bucket
}

// External reports whether the bucket is managed outside PandaWiki.
func (c *MinioClient) External() bool {
	return c.config.S3.External
}

// sign url
func (c *MinioClient) SignURL(ctx context.Context, bucket, object string, expires time.Duration) (string, error) {
	url, err := c.PresignedGetObject(ctx, bucket, object, expires, nil)
	if err != nil {
		return "", err
	}
	return url.String(), nil
}
