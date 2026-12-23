package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// OpenAI API 请求结构体
//
// Only model (echoed back), messages, stream and stream_options are used;
// the other parameters are accepted so that ordinary clients work, and
// ignored: which model answers and how is set in the admin console.
type OpenAICompletionsRequest struct {
	Model string `json:"model" validate:"required,max=128"`
	// Messages: at most 100; the last one of role "user" is the question,
	// the others are not used
	Messages         []OpenAIMessage       `json:"messages" validate:"required"`
	Stream           bool                  `json:"stream,omitempty"`
	StreamOptions    *OpenAIStreamOptions  `json:"stream_options,omitempty"`
	Temperature      *float64              `json:"temperature,omitempty"`
	MaxTokens        *int                  `json:"max_tokens,omitempty"`
	TopP             *float64              `json:"top_p,omitempty"`
	FrequencyPenalty *float64              `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64              `json:"presence_penalty,omitempty"`
	Stop             any                   `json:"stop,omitempty"` // string or array
	User             string                `json:"user,omitempty"`
	Tools            []OpenAITool          `json:"tools,omitempty"`
	ToolChoice       any                   `json:"tool_choice,omitempty"` // string or object
	ResponseFormat   *OpenAIResponseFormat `json:"response_format,omitempty"`
}

type OpenAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// MessageContent 支持字符串或内容数组
type MessageContent struct {
	isString bool
	strValue string
	arrValue []OpenAIContentPart
}

// OpenAIContentPart 表示内容数组中的单个元素
type OpenAIContentPart struct {
	Type     string                `json:"type"`
	Text     string                `json:"text,omitempty"`
	ImageURL *OpenAIContentPartURL `json:"image_url,omitempty"`
}

// OpenAIContentPartURL represents the image_url field in content parts
type OpenAIContentPartURL struct {
	URL string `json:"url"`
}

// UnmarshalJSON 自定义解析，支持 string 或 array 格式
func (mc *MessageContent) UnmarshalJSON(data []byte) error {
	// 尝试解析为字符串
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		mc.isString = true
		mc.strValue = str
		return nil
	}

	// 尝试解析为数组
	var arr []OpenAIContentPart
	if err := json.Unmarshal(data, &arr); err == nil {
		mc.isString = false
		mc.arrValue = arr
		return nil
	}

	return fmt.Errorf("content must be string or array")
}

// MarshalJSON 自定义序列化
func (mc *MessageContent) MarshalJSON() ([]byte, error) {
	if mc.isString {
		return json.Marshal(mc.strValue)
	}
	return json.Marshal(mc.arrValue)
}

// NewStringContent 创建字符串类型的 MessageContent
func NewStringContent(s string) *MessageContent {
	return &MessageContent{
		isString: true,
		strValue: s,
	}
}

// NewArrayContent 创建数组类型的 MessageContent
func NewArrayContent(parts []OpenAIContentPart) *MessageContent {
	return &MessageContent{
		isString: false,
		arrValue: parts,
	}
}

// HasNonText reports whether the content has parts other than text (images,
// audio, files).
func (mc *MessageContent) HasNonText() bool {
	for _, part := range mc.arrValue {
		if part.Type != "text" {
			return true
		}
	}
	return false
}

// String 获取文本内容
func (mc *MessageContent) String() string {
	if mc.isString {
		return mc.strValue
	}
	// 从数组中提取文本
	var builder strings.Builder
	for _, part := range mc.arrValue {
		if part.Type == "text" {
			if builder.Len() > 0 && part.Text != "" {
				builder.WriteString(" ")
			}
			builder.WriteString(part.Text)
		}
	}
	return builder.String()
}

type OpenAIMessage struct {
	Role       string           `json:"role" validate:"required"`
	Content    *MessageContent  `json:"content,omitempty"`
	Name       string           `json:"name,omitempty"`
	ToolCalls  []OpenAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type OpenAITool struct {
	Type     string          `json:"type" validate:"required"`
	Function *OpenAIFunction `json:"function,omitempty"`
}

type OpenAIFunction struct {
	Name        string                 `json:"name" validate:"required"`
	Description string                 `json:"description,omitempty"`
	Parameters  map[string]interface{} `json:"parameters,omitempty"`
}

type OpenAIToolCall struct {
	ID       string             `json:"id" validate:"required"`
	Type     string             `json:"type" validate:"required"`
	Function OpenAIFunctionCall `json:"function" validate:"required"`
}

type OpenAIFunctionCall struct {
	Name      string `json:"name" validate:"required"`
	Arguments string `json:"arguments" validate:"required"`
}

type OpenAIResponseFormat struct {
	Type string `json:"type" validate:"required"`
}

// OpenAI API 响应结构体
type OpenAICompletionsResponse struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []OpenAIChoice `json:"choices"`
	Usage   *OpenAIUsage   `json:"usage,omitempty"`
}

type OpenAIChoice struct {
	Index        int            `json:"index"`
	Message      OpenAIMessage  `json:"message"`
	FinishReason string         `json:"finish_reason"`
	Delta        *OpenAIMessage `json:"delta,omitempty"` // for streaming
}

type OpenAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// OpenAI 流式响应结构体
type OpenAIStreamResponse struct {
	ID      string               `json:"id"`
	Object  string               `json:"object"`
	Created int64                `json:"created"`
	Model   string               `json:"model"`
	Choices []OpenAIStreamChoice `json:"choices"`
	Usage   *OpenAIUsage         `json:"usage,omitempty"`
}

type OpenAIStreamChoice struct {
	Index int         `json:"index"`
	Delta OpenAIDelta `json:"delta"`
	// FinishReason: null until the last chunk
	FinishReason *string `json:"finish_reason"`
}

// OpenAIDelta is what a chunk adds to the answer: the role in the first
// chunk, text in the following ones, nothing in the last.
type OpenAIDelta struct {
	Role    string  `json:"role,omitempty"`
	Content *string `json:"content,omitempty"`
}

// OpenAI 错误响应结构体
type OpenAIErrorResponse struct {
	Error OpenAIError `json:"error"`
}

type OpenAIError struct {
	Message string `json:"message"`
	// Type: invalid_request_error, permission_error, requests (limits) or
	// server_error
	Type string `json:"type"`
	// Param: the request parameter at fault, or null
	Param *string `json:"param"`
	// Code: e.g. invalid_api_key, rate_limit_exceeded, content_filter, or
	// null
	Code *string `json:"code"`
}
