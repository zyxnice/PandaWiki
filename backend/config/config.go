package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Log           LogConfig    `mapstructure:"log"`
	HTTP          HTTPConfig   `mapstructure:"http"`
	AdminPassword string       `mapstructure:"admin_password"`
	PG            PGConfig     `mapstructure:"pg"`
	DB            DBConfig     `mapstructure:"db"` // business database driver: postgres (default) or mysql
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
	// Wecom is the WeCom (企业微信) single sign-on configuration.
	Wecom WecomConfig `mapstructure:"wecom"`
	// MCP configures the document MCP endpoint of the admin console
	// (POST /api/mcp).
	MCP MCPConfig `mapstructure:"-"`
}

// MCPConfig configures POST /api/mcp, where Claude Code, Codex and other MCP
// clients maintain drafts with personal MCP tokens. Set from the
// environment only.
type MCPConfig struct {
	// Enabled (MCP_ENABLED, default true): off answers 404 on /api/mcp and
	// hides "我的 MCP 密钥" in the admin console; tokens can still be listed
	// and revoked.
	Enabled bool
	// AllowedHosts (MCP_ALLOWED_HOSTS, comma separated "host" or
	// "host:port", lower case): Host headers /api/mcp answers. The host of
	// WECOM_ADMIN_CONSOLE_URL is always added, and so are localhost,
	// 127.0.0.1 and [::1] (any port). A "host" entry matches without a port
	// or with :80 / :443; "host:port" matches exactly. Other hosts get 403
	// (DNS rebinding).
	AllowedHosts []string
	// AllowedOrigins (MCP_ALLOWED_ORIGINS, comma separated
	// "scheme://host[:port]", lower case): a request with an Origin header
	// not listed gets 403. Command-line clients send no Origin. Empty by
	// default: no browser page may call the endpoint.
	AllowedOrigins []string
	// MaxConcurrent (MCP_MAX_CONCURRENCY): MCP requests one api process
	// handles at the same time; each uses at most one database connection
	// at a time, so MCP never holds more than this many connections of the
	// pool. Default: 3 (with MySQL: 3/10 of DB_MAX_OPEN_CONNS, at least 1).
	MaxConcurrent int
	// ReaderEnabled (MCP_READER_ENABLED, default true): off, readers can
	// neither create nor use read-only keys on any knowledge base; keys can
	// still be listed and revoked. On, each knowledge base has its own
	// switch, off by default.
	ReaderEnabled bool
	// ReaderMaxConcurrent (MCP_READER_MAX_CONCURRENCY): MaxConcurrent for the
	// readers' service, counted separately. Same default.
	ReaderMaxConcurrent int
}

// WecomConfig configures WeCom (企业微信) web OAuth login for the admin
// console and for knowledge bases whose access_settings.source_type is
// "wecom". Login is enabled only when CorpID, AgentID, Secret and
// CallbackBaseURL are all set.
type WecomConfig struct {
	CorpID  string `mapstructure:"corp_id"`
	AgentID string `mapstructure:"agent_id"`
	// Secret is read only from the WECOM_SECRET environment variable (a
	// Kubernetes Secret). It is never read from the config file and must
	// never be logged.
	Secret string `mapstructure:"-"`
	// CallbackBaseURL is the scheme+host registered as the trusted domain /
	// OAuth callback domain of the WeCom app, e.g. https://wiki.example.com.
	CallbackBaseURL string `mapstructure:"callback_base_url"`
	// AdminConsoleURL is the admin console origin the admin login returns to,
	// e.g. https://wiki-admin.example.com. Empty disables admin console login.
	AdminConsoleURL string `mapstructure:"admin_console_url"`
	// AdminUserIDs are the WeCom userids that may sign in to the admin
	// console. They get role "admin"; nobody else can use WeCom to sign in
	// to the admin console.
	AdminUserIDs []string `mapstructure:"admin_userids"`
	// AllowedUserIDs and AllowedDepartments restrict knowledge base access.
	// When both are empty every member of the corp is allowed. A member is
	// allowed if listed in AllowedUserIDs or AdminUserIDs, or if one of the
	// member's departments is, or is below, an allowed department.
	AllowedUserIDs     []string `mapstructure:"allowed_userids"`
	AllowedDepartments []int64  `mapstructure:"allowed_departments"`
	// DomainVerifyFile / DomainVerifyContent serve the WeCom trusted-domain
	// ownership check file (WW_verify_*.txt) at the site root.
	DomainVerifyFile    string `mapstructure:"domain_verify_file"`
	DomainVerifyContent string `mapstructure:"domain_verify_content"`
	// ReturnHosts (WECOM_KB_RETURN_HOSTS) are the knowledge-base domains,
	// other than the callback domain, that a knowledge-base login may
	// return to: "wiki-a.example.com", or "wiki-a.example.com:8443" for a
	// non-default port; lower case. WeCom only redirects to the callback
	// domain (its trusted domain), which then hands the browser a one-time
	// ticket for the knowledge base's own domain. A domain must also be one
	// of the knowledge base's own domains. Empty: logins return to the
	// callback domain only.
	ReturnHosts []string `mapstructure:"return_hosts"`
}

// Enabled reports whether WeCom login is fully configured.
func (w WecomConfig) Enabled() bool {
	return w.CorpID != "" && w.AgentID != "" && w.Secret != "" && w.CallbackBaseURL != ""
}

// AdminEnabled reports whether WeCom login to the admin console is available.
func (w WecomConfig) AdminEnabled() bool {
	return w.Enabled() && w.AdminConsoleURL != "" && len(w.AdminUserIDs) > 0
}

// validate rejects a half-configured WeCom block so a typo fails startup
// instead of silently disabling the login.
func (w WecomConfig) validate() error {
	if w.DomainVerifyFile != "" && !wecomVerifyFileRe.MatchString(w.DomainVerifyFile) {
		return fmt.Errorf("wecom: WECOM_DOMAIN_VERIFY_FILE %q must look like WW_verify_xxx.txt", w.DomainVerifyFile)
	}
	set := 0
	for _, v := range []string{w.CorpID, w.AgentID, w.Secret, w.CallbackBaseURL} {
		if v != "" {
			set++
		}
	}
	if set == 0 {
		return nil
	}
	if set != 4 {
		return errors.New("wecom: WECOM_CORP_ID, WECOM_AGENT_ID, WECOM_SECRET and WECOM_CALLBACK_BASE_URL must be set together")
	}
	if !strings.HasPrefix(w.CorpID, "ww") && !strings.HasPrefix(w.CorpID, "wx") {
		return fmt.Errorf("wecom: WECOM_CORP_ID %q does not look like a corp id (ww...)", w.CorpID)
	}
	if _, err := strconv.ParseInt(w.AgentID, 10, 64); err != nil {
		return fmt.Errorf("wecom: WECOM_AGENT_ID %q must be a number", w.AgentID)
	}
	for _, h := range w.ReturnHosts {
		if u, err := url.Parse("https://" + h); err != nil || u.Host != h || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("wecom: WECOM_KB_RETURN_HOSTS entry %q must be a domain such as wiki.example.com", h)
		}
	}
	for name, raw := range map[string]string{"WECOM_CALLBACK_BASE_URL": w.CallbackBaseURL, "WECOM_ADMIN_CONSOLE_URL": w.AdminConsoleURL} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return fmt.Errorf("wecom: %s %q must be an origin like https://wiki.example.com", name, raw)
		}
	}
	return nil
}

var wecomVerifyFileRe = regexp.MustCompile(`^WW_verify_[A-Za-z0-9]+\.txt$`)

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
	// TrustedProxyCIDRs lists the networks of the proxies in front of the
	// api (TRUSTED_PROXY_CIDRS, comma separated): X-Forwarded-For entries
	// added by them are believed, anything else is the client. Loopback is
	// always trusted. Empty means only loopback: behind a proxy every
	// client then looks like the proxy.
	TrustedProxyCIDRs []netip.Prefix `mapstructure:"-"`
	// ProxyMark is a random value of this process, sent along by Caddy
	// with the requests the front end passes on to the api
	// (consts.HeaderProxyMark): a request that brings it back came through
	// our own Caddy, so its peer, the front end, is believed like an entry
	// of TrustedProxyCIDRs. Empty: no request is.
	//
	// Set only with PROXY_MARK_ENABLED=true (default false), because it
	// depends on the front end not telling others: the official image
	// reports the headers of failed pages to sentry.baizhi.cloud, which has
	// to be blocked for it (deploy/ack/app.yaml does).
	ProxyMark string `mapstructure:"-"`
	// ShareChatPerMinute limits public chat/search requests per client IP
	// (IPv6 per /64) and minute (SHARE_CHAT_RATE_PER_MIN, default 120,
	// 0 turns it off). An office behind one NAT address shares it.
	ShareChatPerMinute int `mapstructure:"-"`
}

type PGConfig struct {
	DSN string `mapstructure:"dsn"`
}

const (
	DBDriverPostgres = "postgres"
	DBDriverMySQL    = "mysql"
)

// DBConfig selects the business database. postgres (default) keeps the
// upstream behaviour; mysql uses MySQLDSN and store/pg/migration_mysql.
type DBConfig struct {
	Driver string `mapstructure:"driver"`
	// MySQLDSN is a go-sql-driver DSN, e.g.
	// user:pass@tcp(host:3306)/pandawiki. charset, parseTime, loc and
	// time_zone are forced by the application.
	MySQLDSN string `mapstructure:"mysql_dsn"`
	// MySQLDatabase is the database PandaWiki expects to own (env
	// MYSQL_DATABASE). Startup is refused when the DSN connects to any other
	// database, so a DSN copied from another service cannot touch its data.
	MySQLDatabase string `mapstructure:"mysql_database"`
	// MaxOpenConns / MaxIdleConns bound the connection pool per process.
	// Only used by mysql (defaults 10 / 2); postgres keeps the upstream pool.
	MaxOpenConns int `mapstructure:"max_open_conns"`
	MaxIdleConns int `mapstructure:"max_idle_conns"`
	// QueryTimeoutSeconds bounds every MySQL statement whose context has no
	// deadline, and is sent as max_execution_time for SELECTs. Default 10.
	QueryTimeoutSeconds int `mapstructure:"query_timeout_seconds"`
}

// IsMySQL reports whether the business database is MySQL.
func (d DBConfig) IsMySQL() bool { return d.Driver == DBDriverMySQL }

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
	Provider string        `mapstructure:"provider"`
	CTRAG    CTRAGConfig   `mapstructure:"ct_rag"`
	Builtin  BuiltinConfig `mapstructure:"builtin"`
}

// BuiltinConfig tunes RAG_PROVIDER=builtin. Zero values take the defaults.
type BuiltinConfig struct {
	// WriteRowsPerSec / WriteBytesPerSec cap the rows written to and deleted
	// from the retrieval tables per process (default 200 rows/s, 2 MiB/s).
	WriteRowsPerSec  int `mapstructure:"write_rows_per_sec"`
	WriteBytesPerSec int `mapstructure:"write_bytes_per_sec"`
	// SearchConcurrency bounds concurrent searches per process (default 4).
	SearchConcurrency int `mapstructure:"search_concurrency"`
	// MaxIndexChunks caps the chunks held in memory (default 500000, about
	// 1 GiB at 1024 dimensions).
	MaxIndexChunks int `mapstructure:"max_index_chunks"`
	// ReconcileIntervalMinutes: how often the consumer checks the retrieval
	// tables against the knowledge bases (default 30).
	ReconcileIntervalMinutes int `mapstructure:"reconcile_interval_minutes"`
}

type CTRAGConfig struct {
	BaseURL string `mapstructure:"base_url"`
	APIKey  string `mapstructure:"api_key"`
}

type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Username string `mapstructure:"username"` // ACL user, e.g. an Aliyun Redis account
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	// KeyPrefix is prepended to every key PandaWiki reads, writes, scans or
	// deletes (sessions included), e.g. "pandawiki:". Empty = legacy keys.
	KeyPrefix string `mapstructure:"key_prefix"`
}

type AuthConfig struct {
	Type string    `mapstructure:"type"`
	JWT  JWTConfig `mapstructure:"jwt"`
	// PasswordLoginDisabled turns off account/password login to the admin
	// console (ADMIN_PASSWORD_LOGIN=false; default on). Only allowed when
	// WeCom admin login is configured, so the console stays reachable.
	PasswordLoginDisabled bool `mapstructure:"-"`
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
	// business database driver
	if env := strings.TrimSpace(os.Getenv("DB_DRIVER")); env != "" {
		c.DB.Driver = strings.ToLower(env)
	}
	if env := os.Getenv("MYSQL_DSN"); env != "" {
		c.DB.MySQLDSN = env
	}
	if env := strings.TrimSpace(os.Getenv("MYSQL_DATABASE")); env != "" {
		c.DB.MySQLDatabase = env
	}
	intEnv := func(key string, dst *int) {
		env := strings.TrimSpace(os.Getenv(key))
		if env == "" {
			return
		}
		n, err := strconv.Atoi(env)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("invalid %s=%q: must be a non-negative integer", key, env))
			return
		}
		*dst = n
	}
	intEnv("DB_MAX_OPEN_CONNS", &c.DB.MaxOpenConns)
	intEnv("DB_MAX_IDLE_CONNS", &c.DB.MaxIdleConns)
	intEnv("DB_QUERY_TIMEOUT_SECONDS", &c.DB.QueryTimeoutSeconds)
	switch c.DB.Driver {
	case "", DBDriverPostgres:
		c.DB.Driver = DBDriverPostgres
	case DBDriverMySQL:
		if c.DB.MySQLDSN == "" {
			errs = append(errs, errors.New("DB_DRIVER=mysql requires MYSQL_DSN"))
		}
		if c.DB.MySQLDatabase == "" {
			errs = append(errs, errors.New("DB_DRIVER=mysql requires MYSQL_DATABASE (the database PandaWiki owns)"))
		}
	default:
		errs = append(errs, fmt.Errorf("invalid DB_DRIVER=%q: use postgres or mysql", c.DB.Driver))
	}
	// nats
	if env := os.Getenv("MQ_NATS_SERVER"); env != "" {
		c.MQ.NATS.Server = env
	}
	// rag
	if env := os.Getenv("RAG_CT_RAG_BASE_URL"); env != "" {
		c.RAG.CTRAG.BaseURL = env
	}
	if env := strings.TrimSpace(os.Getenv("RAG_PROVIDER")); env != "" {
		c.RAG.Provider = strings.ToLower(env)
	}
	intEnv("RAG_WRITE_ROWS_PER_SEC", &c.RAG.Builtin.WriteRowsPerSec)
	intEnv("RAG_WRITE_BYTES_PER_SEC", &c.RAG.Builtin.WriteBytesPerSec)
	intEnv("RAG_SEARCH_CONCURRENCY", &c.RAG.Builtin.SearchConcurrency)
	intEnv("RAG_MAX_INDEX_CHUNKS", &c.RAG.Builtin.MaxIndexChunks)
	intEnv("RAG_RECONCILE_INTERVAL_MINUTES", &c.RAG.Builtin.ReconcileIntervalMinutes)
	switch c.RAG.Provider {
	case "", "ct":
		c.RAG.Provider = "ct"
	case "builtin":
		if !c.DB.IsMySQL() {
			errs = append(errs, errors.New("RAG_PROVIDER=builtin requires DB_DRIVER=mysql"))
		}
	default:
		errs = append(errs, fmt.Errorf("invalid RAG_PROVIDER=%q: use ct or builtin", c.RAG.Provider))
	}
	// redis
	if env := os.Getenv("REDIS_ADDR"); env != "" {
		c.Redis.Addr = env
	}
	if env := os.Getenv("REDIS_USERNAME"); env != "" {
		c.Redis.Username = env
	}
	if env := os.Getenv("REDIS_DB"); env != "" {
		db, err := strconv.Atoi(strings.TrimSpace(env))
		if err != nil || db < 0 {
			errs = append(errs, fmt.Errorf("invalid REDIS_DB=%q: must be a non-negative integer", env))
		} else {
			c.Redis.DB = db
		}
	}
	if env := os.Getenv("REDIS_KEY_PREFIX"); env != "" {
		c.Redis.KeyPrefix = env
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
	// wecom sso
	strEnv := func(key string, dst *string) {
		if env := strings.TrimSpace(os.Getenv(key)); env != "" {
			*dst = env
		}
	}
	strEnv("WECOM_CORP_ID", &c.Wecom.CorpID)
	strEnv("WECOM_AGENT_ID", &c.Wecom.AgentID)
	strEnv("WECOM_SECRET", &c.Wecom.Secret)
	strEnv("WECOM_CALLBACK_BASE_URL", &c.Wecom.CallbackBaseURL)
	strEnv("WECOM_ADMIN_CONSOLE_URL", &c.Wecom.AdminConsoleURL)
	strEnv("WECOM_DOMAIN_VERIFY_FILE", &c.Wecom.DomainVerifyFile)
	strEnv("WECOM_DOMAIN_VERIFY_CONTENT", &c.Wecom.DomainVerifyContent)
	if env := os.Getenv("WECOM_ADMIN_USERIDS"); env != "" {
		c.Wecom.AdminUserIDs = splitList(env)
	}
	if env := os.Getenv("WECOM_ALLOWED_USERIDS"); env != "" {
		c.Wecom.AllowedUserIDs = splitList(env)
	}
	if env := os.Getenv("WECOM_KB_RETURN_HOSTS"); env != "" {
		c.Wecom.ReturnHosts = splitList(env)
	}
	c.Wecom.ReturnHosts = lowerAll(c.Wecom.ReturnHosts)
	// WeCom userids are case-insensitive; compare them in lower case
	c.Wecom.AdminUserIDs = lowerAll(c.Wecom.AdminUserIDs)
	c.Wecom.AllowedUserIDs = lowerAll(c.Wecom.AllowedUserIDs)
	if env := os.Getenv("TRUSTED_PROXY_CIDRS"); env != "" {
		for _, p := range splitList(env) {
			prefix, err := parseCIDROrIP(p)
			if err != nil {
				errs = append(errs, fmt.Errorf("invalid entry in TRUSTED_PROXY_CIDRS: %q (want CIDRs such as 10.0.0.0/8)", p))
				continue
			}
			c.HTTP.TrustedProxyCIDRs = append(c.HTTP.TrustedProxyCIDRs, prefix)
		}
	}
	var proxyMark bool
	boolEnv("PROXY_MARK_ENABLED", &proxyMark, false)
	if proxyMark {
		c.HTTP.ProxyMark = rand.Text()
	}
	c.HTTP.ShareChatPerMinute = 120
	intEnv("SHARE_CHAT_RATE_PER_MIN", &c.HTTP.ShareChatPerMinute)
	// MCP endpoint
	c.MCP.Enabled = true
	boolEnv("MCP_ENABLED", &c.MCP.Enabled, false)
	c.MCP.ReaderEnabled = true
	boolEnv("MCP_READER_ENABLED", &c.MCP.ReaderEnabled, false)
	c.MCP.AllowedHosts = lowerAll(splitList(os.Getenv("MCP_ALLOWED_HOSTS")))
	c.MCP.AllowedOrigins = nil
	for _, o := range lowerAll(splitList(os.Getenv("MCP_ALLOWED_ORIGINS"))) {
		o = strings.TrimRight(o, "/")
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
			errs = append(errs, fmt.Errorf("invalid entry in MCP_ALLOWED_ORIGINS: %q (want scheme://host[:port])", o))
			continue
		}
		c.MCP.AllowedOrigins = append(c.MCP.AllowedOrigins, o)
	}
	intEnv("MCP_MAX_CONCURRENCY", &c.MCP.MaxConcurrent)
	intEnv("MCP_READER_MAX_CONCURRENCY", &c.MCP.ReaderMaxConcurrent)
	for _, n := range []*int{&c.MCP.MaxConcurrent, &c.MCP.ReaderMaxConcurrent} {
		if *n == 0 {
			*n = 3
			if c.DB.IsMySQL() && c.DB.MaxOpenConns > 0 {
				*n = max(1, c.DB.MaxOpenConns*3/10)
			}
		}
	}
	if env := os.Getenv("WECOM_ALLOWED_DEPARTMENTS"); env != "" {
		c.Wecom.AllowedDepartments = nil
		for _, p := range splitList(env) {
			id, err := strconv.ParseInt(p, 10, 64)
			if err != nil || id <= 0 {
				errs = append(errs, fmt.Errorf("invalid department id in WECOM_ALLOWED_DEPARTMENTS: %q", p))
				continue
			}
			c.Wecom.AllowedDepartments = append(c.Wecom.AllowedDepartments, id)
		}
	}
	c.Wecom.CallbackBaseURL = strings.TrimRight(c.Wecom.CallbackBaseURL, "/")
	c.Wecom.AdminConsoleURL = strings.TrimRight(c.Wecom.AdminConsoleURL, "/")
	if err := c.Wecom.validate(); err != nil {
		errs = append(errs, err)
	}
	boolEnv("ADMIN_PASSWORD_LOGIN", &c.Auth.PasswordLoginDisabled, true)
	if c.Auth.PasswordLoginDisabled && !c.Wecom.AdminEnabled() {
		errs = append(errs, errors.New("ADMIN_PASSWORD_LOGIN=false needs WeCom admin login (WECOM_CORP_ID, WECOM_AGENT_ID, WECOM_SECRET, WECOM_CALLBACK_BASE_URL, WECOM_ADMIN_CONSOLE_URL and WECOM_ADMIN_USERIDS): refusing to leave the admin console without any way in"))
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
	if c.Redis.DB < 0 { // redis.db from the config file
		errs = append(errs, fmt.Errorf("invalid redis db %d: must be a non-negative integer", c.Redis.DB))
	}
	return errors.Join(errs...)
}

func lowerAll(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		out = append(out, strings.ToLower(strings.TrimSpace(v)))
	}
	return out
}

func parseCIDROrIP(v string) (netip.Prefix, error) {
	if strings.Contains(v, "/") {
		p, err := netip.ParsePrefix(v)
		return p.Masked(), err
	}
	a, err := netip.ParseAddr(v)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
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

// CheckAPIServer checks settings only the HTTP api needs. With
// DB_DRIVER=mysql (the deploy/ack setup: ALB -> NodePort -> proxies -> api)
// TRUSTED_PROXY_CIDRS must be set, or every client would look like the
// proxy and share one login and chat limit; set it to 127.0.0.1/32 to say
// that nothing but the in-pod proxies stands in front of the api.
func (c *Config) CheckAPIServer() error {
	if c.DB.IsMySQL() && len(c.HTTP.TrustedProxyCIDRs) == 0 {
		return errors.New("TRUSTED_PROXY_CIDRS is required with DB_DRIVER=mysql (deploy/ack): list the addresses of the proxies in front of the api (the ALB), see deploy/ack/README.md")
	}
	return nil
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
