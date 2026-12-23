package domain

type SSEEvent struct {
	Type        string               `json:"type"`
	Content     string               `json:"content"`
	ChunkResult *NodeContentChunkSSE `json:"chunk_result,omitempty"`
	Error       string               `json:"error,omitempty"`
	// Blocked: an "error" because the question contains a blocked word, not
	// because answering failed; not sent to web clients
	Blocked bool `json:"-"`
	// Usage: the tokens used, with "done"; not sent to web clients
	Usage *OpenAIUsage `json:"-"`
}
