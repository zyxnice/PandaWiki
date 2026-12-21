package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Log           LogConfig    `mapstructure:"log"`
	HTTP          HTTPConfig   `mapstructure:"http"`
	AdminPassword string       `mapstructure:"admin_password"`
	PG            PGConfig     `mapstructure:"pg"`
	MQ            MQConfig     `mapstructure:"mq"`
	RAG           RAGConfig    `mapstructure:"rag"`
	Redis         RedisConfig  `mapstructure:"redis"`
	Auth          AuthConfig   `mapstructure:"auth"`
	S3            S3Config     `mapstructure:"s3"`
	Sentry        SentryConfig `mapstructure:"sentry"`
	CaddyAPI      string       `mapstructure:"caddy_api"`
	SubnetPrefix  string       `mapstructure:"subnet_prefix"`
	// Upstreams are the addresses (host:port) pushed to Caddy for reverse proxying.
	// Empty values fall back to the fixed docker-compose IPs derived from SubnetPrefix.
	Upstreams UpstreamsConfig `mapstructure:"upstreams"`
	// TelemetryDisabled turns off the usage report to baizhi.cloud.
	TelemetryDisabled bool          `mapstructure:"telemetry_disabled"`
	Crawler           CrawlerConfig `mapstructure:"crawler"`
}

type UpstreamsConfig struct {
	API        string `mapstructure:"api"`
	App        string `mapstructure:"app"`
	StaticFile string `mapstructure:"static_file"`
}

type CrawlerConfig struct {
	// BaseURL is the anydoc crawler service base URL.
	BaseURL string `mapstructure:"base_url"`
	// UploadURL is the API endpoint the crawler posts exported files to.
	UploadURL string `mapstructure:"upload_url"`
	// UploadToken, when set, is required on /api/v1/file/upload/anydoc
	// (query "token" or header "X-Upload-Token"), replacing the fixed IP check.
	UploadToken string `mapstructure:"upload_token"`
	// UploadAllowedCIDRs, when set, are the client networks allowed to call
	// /api/v1/file/upload/anydoc, replacing the fixed IP check.
	UploadAllowedCIDRs []string `mapstructure:"upload_allowed_cidrs"`
}

type LogConfig struct {
	Level int `mapstructure:"level"`
}

type HTTPConfig struct {
	Port int `mapstructure:"port"`
}

type PGConfig struct {
	DSN string `mapstructure:"dsn"`
}

type MQConfig struct {
	Type string     `mapstructure:"type"`
	NATS NATSConfig `mapstructure:"nats"`
}

type NATSConfig struct {
	Server   string `mapstructure:"server"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
}

type RAGConfig struct {
	Provider string      `mapstructure:"provider"`
	CTRAG    CTRAGConfig `mapstructure:"ct_rag"`
}

type CTRAGConfig struct {
	BaseURL string `mapstructure:"base_url"`
	APIKey  string `mapstructure:"api_key"`
}

type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
}

type AuthConfig struct {
	Type string    `mapstructure:"type"`
	JWT  JWTConfig `mapstructure:"jwt"`
}

type JWTConfig struct {
	Secret string `mapstructure:"secret"`
}

type S3Config struct {
	Endpoint  string `mapstructure:"endpoint"`
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	// Region is the signing region. Empty keeps the legacy behaviour.
	Region string `mapstructure:"region"`
	// Bucket defaults to "static-file". Public URLs always keep the /static-file/ prefix.
	Bucket string `mapstructure:"bucket"`
	// UseSSL enables HTTPS to the S3 endpoint.
	UseSSL bool `mapstructure:"use_ssl"`
	// BucketLookup is the addressing style: "auto" (default), "path" or "dns"
	// (virtual-hosted style, required by Aliyun OSS).
	BucketLookup string `mapstructure:"bucket_lookup"`
	// External marks the bucket as managed outside PandaWiki (e.g. Aliyun OSS):
	// the bucket is never created, no public-read policy is applied, and
	// /static-file/* is served by the API through a private proxy.
	External bool `mapstructure:"external"`
	// InternalBaseURL is the in-cluster base URL other services use to fetch
	// "/static-file/<key>" (crawler, wechat). Defaults to the bundled MinIO.
	InternalBaseURL string `mapstructure:"internal_base_url"`
	// AllowPublicPolicy allows applying the public-read policy when PandaWiki
	// creates the bucket on an endpoint other than the bundled MinIO. Off by
	// default so a misconfigured cloud bucket is never made public.
	AllowPublicPolicy bool `mapstructure:"allow_public_policy"`
	// SendContentMD5 sends Content-MD5 instead of the SDK's automatic CRC32C
	// checksums (for S3-compatible stores that reject x-amz-checksum-*).
	SendContentMD5 bool `mapstructure:"send_content_md5"`
}

type SentryConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	DSN     string `mapstructure:"dsn"`
}

func NewConfig() (*Config, error) {
	// set default config
	SUBNET_PREFIX := os.Getenv("SUBNET_PREFIX")
	if SUBNET_PREFIX == "" {
		SUBNET_PREFIX = "169.254.15"
	}
	defaultConfig := &Config{
		Log: LogConfig{
			Level: 0,
		},
		AdminPassword: "",
		HTTP: HTTPConfig{
			Port: 8000,
		},
		PG: PGConfig{
			DSN: "host=panda-wiki-postgres user=panda-wiki password=panda-wiki-secret dbname=panda-wiki port=5432 sslmode=disable TimeZone=Asia/Shanghai",
		},
		MQ: MQConfig{
			Type: "nats",
			NATS: NATSConfig{
				Server:   fmt.Sprintf("nats://%s.13:4222", SUBNET_PREFIX),
				User:     "panda-wiki",
				Password: "",
			},
		},
		RAG: RAGConfig{
			Provider: "ct",
			CTRAG: CTRAGConfig{
				BaseURL: fmt.Sprintf("http://%s.18:5050", SUBNET_PREFIX),
				APIKey:  "sk-1234567890",
			},
		},
		Redis: RedisConfig{
			Addr:     "panda-wiki-redis:6379",
			Password: "",
		},
		Auth: AuthConfig{
			Type: "jwt",
			JWT:  JWTConfig{Secret: ""},
		},
		S3: S3Config{
			Endpoint:        "panda-wiki-minio:9000",
			AccessKey:       "s3panda-wiki",
			SecretKey:       "",
			Bucket:          "static-file",
			BucketLookup:    "auto",
			InternalBaseURL: "http://panda-wiki-minio:9000",
		},
		Crawler: CrawlerConfig{
			BaseURL:   "http://panda-wiki-crawler:8080",
			UploadURL: "http://panda-wiki-api:8000/api/v1/file/upload/anydoc",
		},
		Sentry: SentryConfig{
			Enabled: true,
			DSN:     "https://2a4cff1ae04b624ffc72663f523024ff@sentry.baizhi.cloud/4",
		},
		CaddyAPI:     "/app/run/caddy-admin.sock",
		SubnetPrefix: "169.254.15",
	}

	viper.AddConfigPath(".")
	viper.AddConfigPath("./config")
	viper.SetConfigName("config")
	viper.SetConfigType("yml")

	// try to read config file
	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			// if config file not found, return default config
			return nil, err
		}
	}

	// merge config file values to default config
	if err := viper.Unmarshal(defaultConfig); err != nil {
		return nil, err
	}

	// finally, override sensitive info with env variables
	if err := overrideWithEnv(defaultConfig); err != nil {
		return nil, err
	}

	return defaultConfig, nil
}

// overrideWithEnv override sensitive info with env variables
// It returns an error for malformed boolean values, so a typo such as
// S3_EXTERNAL=yes fails startup instead of silently falling back.
func overrideWithEnv(c *Config) error {
	var errs []error
	boolEnv := func(key string, dst *bool, invert bool) {
		env := os.Getenv(key)
		if env == "" {
			return
		}
		b, err := strconv.ParseBool(strings.TrimSpace(env))
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid boolean %s=%q", key, env))
			return
		}
		*dst = b != invert
	}
	if env := os.Getenv("POSTGRES_PASSWORD"); env != "" {
		c.PG.DSN = fmt.Sprintf("host=panda-wiki-postgres user=panda-wiki password=%s dbname=panda-wiki port=5432 sslmode=disable TimeZone=Asia/Shanghai", env)
	}
	if env := os.Getenv("NATS_PASSWORD"); env != "" {
		c.MQ.NATS.Password = env
	}
	if env := os.Getenv("REDIS_PASSWORD"); env != "" {
		c.Redis.Password = env
	}
	if env := os.Getenv("JWT_SECRET"); env != "" {
		c.Auth.JWT.Secret = env
	}
	if env := os.Getenv("S3_SECRET_KEY"); env != "" {
		c.S3.SecretKey = env
	}
	if env := os.Getenv("ADMIN_PASSWORD"); env != "" {
		c.AdminPassword = env
	}
	if env := os.Getenv("SUBNET_PREFIX"); env != "" {
		c.SubnetPrefix = env
	}
	// pg
	if env := os.Getenv("PG_DSN"); env != "" {
		c.PG.DSN = env
	}
	// nats
	if env := os.Getenv("MQ_NATS_SERVER"); env != "" {
		c.MQ.NATS.Server = env
	}
	// rag
	if env := os.Getenv("RAG_CT_RAG_BASE_URL"); env != "" {
		c.RAG.CTRAG.BaseURL = env
	}
	// redis
	if env := os.Getenv("REDIS_ADDR"); env != "" {
		c.Redis.Addr = env
	}
	// s3
	if env := os.Getenv("S3_ENDPOINT"); env != "" {
		c.S3.Endpoint = env
	}
	if env := os.Getenv("S3_ACCESS_KEY"); env != "" {
		c.S3.AccessKey = env
	}
	if env := os.Getenv("S3_REGION"); env != "" {
		c.S3.Region = env
	}
	if env := os.Getenv("S3_BUCKET"); env != "" {
		c.S3.Bucket = env
	}
	boolEnv("S3_USE_SSL", &c.S3.UseSSL, false)
	if env := os.Getenv("S3_BUCKET_LOOKUP"); env != "" {
		c.S3.BucketLookup = env
	}
	boolEnv("S3_EXTERNAL", &c.S3.External, false)
	boolEnv("S3_ALLOW_PUBLIC_POLICY", &c.S3.AllowPublicPolicy, false)
	boolEnv("S3_SEND_CONTENT_MD5", &c.S3.SendContentMD5, false)
	if env := os.Getenv("S3_INTERNAL_BASE_URL"); env != "" {
		c.S3.InternalBaseURL = env
	}
	// caddy upstreams
	if env := os.Getenv("UPSTREAM_API"); env != "" {
		c.Upstreams.API = env
	}
	if env := os.Getenv("UPSTREAM_APP"); env != "" {
		c.Upstreams.App = env
	}
	if env := os.Getenv("UPSTREAM_STATIC_FILE"); env != "" {
		c.Upstreams.StaticFile = env
	}
	// crawler
	if env := os.Getenv("CRAWLER_BASE_URL"); env != "" {
		c.Crawler.BaseURL = env
	}
	if env := os.Getenv("CRAWLER_UPLOAD_URL"); env != "" {
		c.Crawler.UploadURL = env
	}
	if env := os.Getenv("CRAWLER_UPLOAD_TOKEN"); env != "" {
		c.Crawler.UploadToken = env
	}
	if env := os.Getenv("CRAWLER_UPLOAD_ALLOWED_CIDRS"); env != "" {
		c.Crawler.UploadAllowedCIDRs = splitList(env)
	}
	// sentry
	if env := os.Getenv("SENTRY_ENABLED"); env != "" {
		c.Sentry.Enabled = env == "true" // upstream semantics, unchanged
	}
	// telemetry
	boolEnv("TELEMETRY_ENABLED", &c.TelemetryDisabled, true)
	if env := os.Getenv("SENTRY_DSN"); env != "" {
		c.Sentry.DSN = env
	}
	// caddy api
	if env := os.Getenv("CADDY_API"); env != "" {
		c.CaddyAPI = env
	}
	// log level
	if env := os.Getenv("LOG_LEVEL"); env != "" {
		if i, err := strconv.Atoi(env); err == nil {
			// -4: debug
			// 0: info
			// 4: warn
			// 8: error
			c.Log.Level = i
		} else {
			fmt.Fprintf(os.Stderr, "Invalid log level: %s with err: %s\n", env, err)
		}
	}
	return errors.Join(errs...)
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// legacyUpstream returns the fixed docker-compose address derived from SubnetPrefix.
func (c *Config) legacyUpstream(suffix string) string {
	prefix := c.SubnetPrefix
	if prefix == "" {
		prefix = "169.254.15"
	}
	return fmt.Sprintf("%s.%s", prefix, suffix)
}

// APIUpstream is the dial address Caddy uses to reach the API.
func (c *Config) APIUpstream() string {
	if c.Upstreams.API != "" {
		return c.Upstreams.API
	}
	return c.legacyUpstream("2:8000")
}

// AppUpstream is the dial address Caddy uses to reach the Next.js app.
func (c *Config) AppUpstream() string {
	if c.Upstreams.App != "" {
		return c.Upstreams.App
	}
	return c.legacyUpstream("112:3010")
}

// StaticFileUpstream is the dial address Caddy uses for /static-file/*.
// With an external bucket the API serves static files itself.
func (c *Config) StaticFileUpstream() string {
	if c.Upstreams.StaticFile != "" {
		return c.Upstreams.StaticFile
	}
	if c.S3.External {
		return c.APIUpstream()
	}
	return c.legacyUpstream("12:9000")
}

// StaticFileInternalURL returns an in-cluster URL for an object key under /static-file/.
func (c *Config) StaticFileInternalURL(key string) string {
	base := strings.TrimRight(c.S3.InternalBaseURL, "/")
	if base == "" {
		base = "http://panda-wiki-minio:9000"
	}
	return fmt.Sprintf("%s/static-file/%s", base, strings.TrimPrefix(key, "/"))
}

func (*Config) GetString(key string) string {
	return viper.GetString(key)
}

func (*Config) GetInt(key string) int {
	return viper.GetInt(key)
}

func (*Config) GetUint64(key string) uint64 {
	return viper.GetUint64(key)
}

func (*Config) GetBool(key string) bool {
	return viper.GetBool(key)
}

func (*Config) GetStringSlice(key string) []string {
	return viper.GetStringSlice(key)
}

func (*Config) GetFloat64(key string) float64 {
	return viper.GetFloat64(key)
}
