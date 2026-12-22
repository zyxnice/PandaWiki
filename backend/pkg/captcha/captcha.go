package captcha

import gocap "github.com/ackcoder/go-cap"

type Captcha struct {
	*gocap.Cap
}

func NewCaptcha() *Captcha {
	return &Captcha{
		Cap: gocap.New(
			gocap.WithChallenge(50, 32, 3),
			gocap.WithChallengeExpires(60*2),
			gocap.WithTokenExpires(60*5),
		),
	}
}

// NewLoginCaptcha is the admin login's captcha: about 80 times the work of
// the public one (256 challenges at difficulty 4, ~16.8M SHA-256 on
// average). The Cap widget spreads it over the browser's cores; a
// single-thread WASM run takes about 1.9 s on an Apple M-series core, so an
// ordinary office PC (2-4 slower cores) needs roughly 1-3 s. It only
// appears after failed logins (pkg/ratelimit) and makes every further guess
// cost that much.
func NewLoginCaptcha() *Captcha {
	return &Captcha{
		Cap: gocap.New(
			gocap.WithChallenge(256, 32, 4),
			gocap.WithChallengeExpires(60*2),
			gocap.WithTokenExpires(60*5),
		),
	}
}
