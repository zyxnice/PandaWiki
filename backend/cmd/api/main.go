package main

import (
	"context"
	"fmt"
	"time"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/setup"
	"github.com/chaitin/panda-wiki/store/rag"
)

// @title panda-wiki API
// @version 1.0
// @description panda-wiki API documentation
// @BasePath /
// @securityDefinitions.apikey	bearerAuth
// @in	header
// @name	Authorization
// @description	Type "Bearer" + a space + your token to authorize
func main() {
	app, err := createApp()
	if err != nil {
		panic(err)
	}
	if err := app.Config.CheckAPIServer(); err != nil {
		panic(err)
	}
	if err := setup.CheckInitCert(); err != nil {
		panic(err)
	}
	if w, ok := app.RAG.(rag.Warmer); ok {
		// Load the retrieval index in the background, batch by batch;
		// searches that arrive earlier wait for it.
		go func() {
			if err := w.Warmup(context.Background()); err != nil {
				app.Logger.Error("warm up retrieval index failed; it is loaded on the first search", log.Error(err))
			}
		}()
	}
	if r, ok := app.RAG.(rag.BackgroundRunner); ok {
		go r.RunSearcher(context.Background())
	}
	// before the first request: Caddy still sends the previous process's mark
	app.KBRepo.StartCaddySync(context.Background(), 10*time.Second)
	port := app.Config.HTTP.Port
	app.Logger.Info(fmt.Sprintf("Starting server on port %d", port))
	app.HTTPServer.Echo.Logger.Fatal(app.HTTPServer.Echo.Start(fmt.Sprintf(":%d", port)))
}
