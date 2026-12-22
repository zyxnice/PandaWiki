//go:build integration

package main

import (
	"os"
	"testing"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

func TestMain(m *testing.M) {
	if os.Getenv(mysqlit.RunMainEnv) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// H1: the migrate process exits, and changes nothing, when MYSQL_DSN points
// at another service's database. (consumer builds NATS and RAG clients before
// the database; it goes through the same pg.NewDB.)
func TestIntegrationMigrateRefusesForeignDatabase(t *testing.T) {
	mysqlit.AssertStartupRefused(t)
}
