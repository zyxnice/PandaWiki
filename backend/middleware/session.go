package middleware

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/boj/redistore"
	"github.com/google/uuid"
	"github.com/gorilla/sessions"
	"github.com/labstack/echo-contrib/session"
	"github.com/labstack/echo/v4"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/log"
	"github.com/chaitin/panda-wiki/store/cache"
)

const (
	SessionKey = "SessionKey"
)

type SessionMiddleware struct {
	logger *log.Logger
	store  *redistore.RediStore
}

func NewSessionMiddleware(logger *log.Logger, config *config.Config, rdb *cache.Cache) (*SessionMiddleware, error) {

	secretKey, err := rdb.GetOrSet(context.Background(), SessionKey, uuid.New().String(), time.Duration(0))
	if err != nil {
		logger.Error("session store create secret key failed: %v", log.Error(err))
		return nil, err
	}

	// redistore keeps its own redigo pool, so it gets the same address,
	// account, DB and key prefix as store/cache.
	store, err := redistore.NewRediStoreWithDB(
		10,
		"tcp",
		config.Redis.Addr,
		config.Redis.Username,
		config.Redis.Password,
		strconv.Itoa(config.Redis.DB),
		[]byte(secretKey.(string)),
	)

	if err != nil {
		logger.Error("init session store failed: %v", log.Error(err))
		return nil, err
	}
	store.SetKeyPrefix(cache.SessionKeyPrefix(config))

	store.Options = &sessions.Options{
		Path:     "/",
		MaxAge:   30 * 86400,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
	}

	return &SessionMiddleware{
		logger: logger.WithModule("middleware.session"),
		store:  store,
	}, nil
}

func (s *SessionMiddleware) Session() echo.MiddlewareFunc {
	return session.MiddlewareWithConfig(session.Config{
		Store: s.store,
	})
}
