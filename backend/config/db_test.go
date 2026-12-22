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
