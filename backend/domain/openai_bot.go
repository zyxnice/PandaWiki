package domain

import (
	"errors"
	"strings"
)

// OpenAIBotKeyPrefix starts every generated key of the question-answering
// API, so that it is told apart from an API token (APITokenPrefix) and a
// personal MCP token.
const OpenAIBotKeyPrefix = "pwqa_"

// IsOpenAIBotKey reports whether s looks like a key of the
// question-answering API.
func IsOpenAIBotKey(s string) bool { return strings.HasPrefix(s, OpenAIBotKeyPrefix) }

var (
	// ErrOpenAIBotKeyInvalid: no key, or not the one of the knowledge base
	ErrOpenAIBotKeyInvalid = errors.New("openai bot key invalid")
	// ErrOpenAIBotDisabled: the right key, but the API is switched off or
	// the knowledge base's site is closed
	ErrOpenAIBotDisabled = errors.New("openai bot disabled")

	// shown to the administrator as they are
	ErrOpenAIBotKeyMissing  = errors.New("请先生成问答机器人密钥，再启用问答机器人 API")
	ErrOpenAIBotKeyReadonly = errors.New("问答机器人密钥由系统生成，不能手动填写；需要更换时请重置密钥。如果刚刚重置过，请刷新页面")
)
