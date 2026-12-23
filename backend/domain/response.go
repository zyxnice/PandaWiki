package domain

type PWResponse struct {
	Message string `json:"message"`
	Success bool   `json:"success"`
	Data    any    `json:"data,omitempty"`
	Code    int    `json:"code"`
}

type PWResponseErrCode PWResponse

var (
	ErrCodeNil              = PWResponseErrCode{"success", true, nil, 0}
	ErrCodePermissionDenied = PWResponseErrCode{"Permission Denied", false, nil, 40003}
	ErrCodeNotFound         = PWResponseErrCode{"Not Found", false, nil, 40004}
	ErrCodeInternalError    = PWResponseErrCode{"Internal Error", false, nil, 50001}
	// ErrCodeCaptchaRequired: the login needs a solved captcha
	// (LoginReq.CaptchaToken) because the account failed too often.
	ErrCodeCaptchaRequired = PWResponseErrCode{"请完成人机验证后再登录", false, nil, 40029}
	// ErrCodeNodeDraftConflict: the draft changed since the caller read it
	// (base_version); Data is the current state (NodeDraftConflict)
	ErrCodeNodeDraftConflict = PWResponseErrCode{"文档已被其他人修改", false, nil, 40009}
	// ErrCodeNodeACLWiden: the change would let more people see, open or
	// ask about some documents; nothing was written. Data is the impact
	// (NodeACLImpact); send the request again with confirm_widen to apply it.
	ErrCodeNodeACLWiden = PWResponseErrCode{"访问范围会变大，请确认", false, nil, 40010}
)
