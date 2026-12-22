//go:build integration

package main

import (
	"os"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

func TestMain(m *testing.M) {
	if os.Getenv(mysqlit.RunMainEnv) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// H1: the api process exits, and changes nothing, when MYSQL_DSN points at
// another service's database.
func TestIntegrationAPIRefusesForeignDatabase(t *testing.T) {
	mr := miniredis.RunT(t) // the api connects to Redis before the database
	mysqlit.AssertStartupRefused(t, "REDIS_ADDR="+mr.Addr())
}
