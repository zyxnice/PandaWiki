package domain

const (
	// Bucket is the public URL path prefix ("/static-file/...") and the default
	// bucket name. The actual bucket is configurable via config.S3Config.Bucket.
	Bucket = "static-file"
)

type ObjectUploadResp struct {
	Key      string `json:"key"`
	Filename string `json:"filename"`
}

type UploadByUrlReq struct {
	KbId string `json:"kb_id"`
	Url  string `json:"url" validate:"required,url"`
}

type AnydocUploadResp struct {
	Code uint   `json:"code"`
	Err  string `json:"err"`
	Data string `json:"data"`
}
