package utils

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

type sqlError struct{}

func (sqlError) Error() string    { return "invalid input: 张三" }
func (sqlError) SQLState() string { return "22021" }

func TestErrorSummary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(50 * time.Millisecond) }))
	host := strings.TrimPrefix(server.URL, "http://")
	get := func(timeout time.Duration) error {
		_, err := (&http.Client{Timeout: timeout}).Get(server.URL + "/search?q=张三")
		return err
	}
	slow := get(time.Millisecond)
	server.Close()
	body, _ := json.Marshal(map[string]string{"input": `张三 "离职"`})
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("get records: %w", fmt.Errorf("API error (status 503): %s", body)), "status 503, *errors.errorString"},
		{fmt.Errorf("error, status code: 400, status: 400 Bad Request, message: %s", body), "status 400, *errors.errorString"},
		{errors.New("张三 123"), "*errors.errorString"},
		{fmt.Errorf("张三: %w", context.DeadlineExceeded), "timeout, context.deadlineExceededError"},
		{fmt.Errorf("张三: %w", context.Canceled), "canceled, *errors.errorString"},
		{fmt.Errorf("张三: %w", sqlError{}), "SQL state 22021, utils.sqlError"},
		{fmt.Errorf("张三: %w", &mysql.MySQLError{Number: 1205, Message: "Lock wait timeout: 张三"}), "mysql 1205, *mysql.MySQLError"},
		{fmt.Errorf("张三: %w", AtStep("get nodes", AtStep("query", errors.New("张三")))), "get nodes, query, *errors.errorString"},
		{slow, "timeout, host " + host + ", *http.timeoutError"},
		{get(time.Second), "connection refused, host " + host + ", syscall.Errno"},
	} {
		if got := ErrorSummary(c.err); got != c.want {
			t.Errorf("%v:\n%s\nwant:\n%s", c.err, got, c.want)
		}
	}
}
