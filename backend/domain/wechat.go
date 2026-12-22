package domain

import (
	"bytes"
	"sync"
)

// ConversationState
type ConversationState struct {
	// KBID is the knowledge base the question was asked in; the answer page
	// (share/v1/app/wechat/service/answer) only serves it for that one.
	KBID             string
	Mutex            sync.Mutex
	Question         string
	Buffer           bytes.Buffer
	IsVisited        bool
	IsDone           bool
	NotificationChan chan string
}

// ConversationManager
var ConversationManager = sync.Map{}

type WechatStatic struct {
	BaseUrl   string `json:"base_url"`
	ImagePath string `json:"image_path"`
}
