package config

import (
	"strings"
	"testing"
)

func TestDBDefaultsToPostgres(t *testing.T) {
	t.Chdir(t.TempDir())
	c, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.DB != (DBConfig{Driver: DBDriverPostgres}) || c.DB.IsMySQL() {
		t.Fatalf("unexpected db defaults: %+v", c.DB)
	}
}

func TestDBMySQLEnv(t *testing.T) {
	t.Setenv("DB_DRIVER", " MySQL ")
	t.Setenv("MYSQL_DSN", "pw:pw@tcp(rm-x:3306)/pandawiki")
	t.Setenv("MYSQL_DATABASE", " pandawiki ")
	t.Setenv("DB_MAX_OPEN_CONNS", "8")
	t.Setenv("DB_MAX_IDLE_CONNS", "1")
	t.Setenv("DB_QUERY_TIMEOUT_SECONDS", "5")
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	want := DBConfig{Driver: DBDriverMySQL, MySQLDSN: "pw:pw@tcp(rm-x:3306)/pandawiki", MySQLDatabase: "pandawiki", MaxOpenConns: 8, MaxIdleConns: 1, QueryTimeoutSeconds: 5}
	if c.DB != want || !c.DB.IsMySQL() {
		t.Fatalf("DB = %+v, want %+v", c.DB, want)
	}
}

func TestDBRejectsBadValues(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"unknown driver":         {"DB_DRIVER": "sqlite"},
		"mysql without dsn":      {"DB_DRIVER": "mysql", "MYSQL_DATABASE": "d"},
		"mysql without database": {"DB_DRIVER": "mysql", "MYSQL_DSN": "a:b@tcp(h)/d"},
		"negative pool":          {"DB_DRIVER": "mysql", "MYSQL_DSN": "a:b@tcp(h)/d", "MYSQL_DATABASE": "d", "DB_MAX_OPEN_CONNS": "-1"},
		"bad timeout":            {"DB_DRIVER": "mysql", "MYSQL_DSN": "a:b@tcp(h)/d", "MYSQL_DATABASE": "d", "DB_QUERY_TIMEOUT_SECONDS": "10s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := NewConfig(); err == nil || !strings.Contains(err.Error(), "DB_") && !strings.Contains(err.Error(), "MYSQL_") {
				t.Fatalf("want startup error, got %v", err)
			}
		})
	}
}

// L-b: the deploy/ack setup (DB_DRIVER=mysql) refuses to start the api
// without TRUSTED_PROXY_CIDRS.
func TestCheckAPIServerNeedsTrustedProxies(t *testing.T) {
	c := &Config{DB: DBConfig{Driver: DBDriverMySQL}}
	if err := c.CheckAPIServer(); err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXY_CIDRS") {
		t.Fatalf("want refusal, got %v", err)
	}
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.19.66.29,172.19.66.30")
	parsed := &Config{}
	if err := overrideWithEnv(parsed); err != nil {
		t.Fatal(err)
	}
	c.HTTP.TrustedProxyCIDRs = parsed.HTTP.TrustedProxyCIDRs
	if err := c.CheckAPIServer(); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{DB: DBConfig{Driver: DBDriverPostgres}}).CheckAPIServer(); err != nil {
		t.Fatalf("postgres (docker compose) keeps working without it: %v", err)
	}
}
