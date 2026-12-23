package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func setWecomEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"WECOM_CORP_ID":             "ww0123456789abcdef",
		"WECOM_AGENT_ID":            "1000002",
		"WECOM_SECRET":              "env-secret",
		"WECOM_CALLBACK_BASE_URL":   "https://wiki.example.com/",
		"WECOM_ADMIN_CONSOLE_URL":   "https://wiki-admin.example.com",
		"WECOM_ADMIN_USERIDS":       "Boss, IT-Admin",
		"WECOM_ALLOWED_USERIDS":     "zhangsan",
		"WECOM_ALLOWED_DEPARTMENTS": "2, 15",
	} {
		t.Setenv(k, v)
	}
}

func TestWecomEnv(t *testing.T) {
	setWecomEnv(t)
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	w := c.Wecom
	if !w.Enabled() || !w.AdminEnabled() {
		t.Fatalf("not enabled: %+v", w)
	}
	if w.CallbackBaseURL != "https://wiki.example.com" {
		t.Errorf("callback = %q (trailing slash not trimmed)", w.CallbackBaseURL)
	}
	if !slices.Equal(w.AdminUserIDs, []string{"boss", "it-admin"}) || !slices.Equal(w.AllowedUserIDs, []string{"zhangsan"}) {
		t.Errorf("ids = %v %v", w.AdminUserIDs, w.AllowedUserIDs)
	}
	if !slices.Equal(w.AllowedDepartments, []int64{2, 15}) {
		t.Errorf("departments = %v", w.AllowedDepartments)
	}
	if len(w.ReturnHosts) != 0 {
		t.Errorf("return hosts = %v", w.ReturnHosts)
	}

	t.Setenv("WECOM_KB_RETURN_HOSTS", "Wiki-A.example.com, wiki-b.example.com:8443")
	c = &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Wecom.ReturnHosts, []string{"wiki-a.example.com", "wiki-b.example.com:8443"}) {
		t.Errorf("return hosts = %v", c.Wecom.ReturnHosts)
	}
}

func TestWecomDisabledByDefault(t *testing.T) {
	c := &Config{}
	if err := overrideWithEnv(c); err != nil {
		t.Fatal(err)
	}
	if c.Wecom.Enabled() || c.Wecom.AdminEnabled() {
		t.Fatal("wecom enabled without config")
	}
}

func TestWecomRejectsBadConfig(t *testing.T) {
	cases := map[string]map[string]string{
		"partial":         {"WECOM_SECRET": ""},
		"bad agent":       {"WECOM_AGENT_ID": "abc"},
		"bad corp":        {"WECOM_CORP_ID": "corp"},
		"callback path":   {"WECOM_CALLBACK_BASE_URL": "https://wiki.example.com/share"},
		"callback scheme": {"WECOM_CALLBACK_BASE_URL": "wiki.example.com"},
		"admin url":       {"WECOM_ADMIN_CONSOLE_URL": "ftp://x"},
		"department":      {"WECOM_ALLOWED_DEPARTMENTS": "2,abc"},
		"verify file":     {"WECOM_DOMAIN_VERIFY_FILE": "../etc/passwd"},
		"return url":      {"WECOM_KB_RETURN_HOSTS": "https://wiki-a.example.com"},
		"return path":     {"WECOM_KB_RETURN_HOSTS": "wiki-a.example.com/x"},
		"return user":     {"WECOM_KB_RETURN_HOSTS": "x@wiki-a.example.com"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			setWecomEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			err := overrideWithEnv(&Config{})
			if err == nil || !strings.Contains(err.Error(), "WECOM") && !strings.Contains(err.Error(), "wecom") {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), "env-secret") {
				t.Fatalf("error leaks secret: %v", err)
			}
		})
	}
}

// The secret must not be settable from the config file (only WECOM_SECRET).
func TestWecomSecretNotReadFromConfigFile(t *testing.T) {
	dir := t.TempDir()
	yml := "wecom:\n  corp_id: ww1\n  agent_id: \"1\"\n  secret: file-secret\n  callback_base_url: https://wiki.example.com\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	viper.Reset()
	t.Cleanup(viper.Reset)
	_, err := NewConfig()
	if err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("err = %v (secret from file must be ignored)", err)
	}

	t.Setenv("WECOM_SECRET", "env-secret")
	viper.Reset()
	c, err := NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Wecom.Secret != "env-secret" || c.Wecom.CorpID != "ww1" {
		t.Fatalf("wecom = %+v", c.Wecom)
	}
}

// N2: password login to the admin console can be turned off only when
// WeCom admin login is fully configured.
func TestAdminPasswordLoginSwitch(t *testing.T) {
	t.Run("default on", func(t *testing.T) {
		c := &Config{}
		if err := overrideWithEnv(c); err != nil || c.Auth.PasswordLoginDisabled {
			t.Fatalf("disabled=%v err=%v", c.Auth.PasswordLoginDisabled, err)
		}
	})
	t.Run("off with wecom admins", func(t *testing.T) {
		setWecomEnv(t)
		t.Setenv("ADMIN_PASSWORD_LOGIN", "false")
		c := &Config{}
		if err := overrideWithEnv(c); err != nil || !c.Auth.PasswordLoginDisabled {
			t.Fatalf("disabled=%v err=%v", c.Auth.PasswordLoginDisabled, err)
		}
	})
	for name, unset := range map[string]string{
		"off without wecom":         "WECOM_CORP_ID",
		"off without admin userids": "WECOM_ADMIN_USERIDS",
		"off without console url":   "WECOM_ADMIN_CONSOLE_URL",
	} {
		t.Run(name, func(t *testing.T) {
			setWecomEnv(t)
			if unset == "WECOM_CORP_ID" {
				for _, k := range []string{"WECOM_CORP_ID", "WECOM_AGENT_ID", "WECOM_SECRET", "WECOM_CALLBACK_BASE_URL"} {
					t.Setenv(k, "")
				}
			} else {
				t.Setenv(unset, "")
			}
			t.Setenv("ADMIN_PASSWORD_LOGIN", "false")
			if err := overrideWithEnv(&Config{}); err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD_LOGIN") {
				t.Fatalf("want refusal, got %v", err)
			}
		})
	}
}
