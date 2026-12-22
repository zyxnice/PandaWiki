package main

import (
	"context"
	"os"
	"time"

	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/rag"
)

func main() {
	app, err := createApp()
	if err != nil {
		panic(err)
	}
	if app.Config.RAG.Provider == "builtin" {
		// Subscriptions exist once createApp returns, so requests enqueued
		// here are not skipped by a fresh durable consumer.
		go recoverRetrieval(app)
		if r, ok := app.RAG.(rag.BackgroundRunner); ok {
			go r.RunMaintainer(context.Background())
		}
	}
	if err := app.MQConsumer.StartConsumerHandlers(context.Background()); err != nil {
		// e.g. NATS lost its streams (emptyDir): exit, Kubernetes restarts
		// the consumer, which re-creates them and re-enqueues unfinished work.
		app.Logger.Error("consumer stopped", log.Error(err))
		os.Exit(1)
	}
	if err := app.MQConsumer.Close(); err != nil {
		panic(err)
	}
}

// recoverRetrieval runs once at start: it re-enqueues documents whose
// indexing never finished, because the queue itself does not survive a NATS
// restart (emptyDir), and then does the retrieval housekeeping (data of
// deleted datasets, reconcile, stale-chunk sweep). Re-enqueueing goes first
// and each step has its own time limit: a long sweep (rate limited, about
// 200 rows/s) must not leave the re-enqueue with an expired context.
func recoverRetrieval(app *App) {
	requeueCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	n, err := app.NodeUsecase.RequeueUnfinishedVectors(requeueCtx)
	cancel()
	if err != nil {
		app.Logger.Error("re-enqueue unfinished documents failed", log.Error(err))
	} else {
		app.Logger.Info("re-enqueued unfinished documents", log.Int("count", n))
	}
	if m, ok := app.RAG.(rag.Maintainer); ok {
		maintainCtx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
		defer cancel()
		if err := m.Maintain(maintainCtx); err != nil {
			app.Logger.Warn("retrieval housekeeping failed", log.Error(err))
		}
	}
}
