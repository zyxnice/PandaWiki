package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// FileSigner signs the addresses under which internal services (importer,
// WeChat customer service) fetch one uploaded file. The signature is a path
// segment in front of the key ("/static-file/sig-<expiry>-<hmac>/<key>"),
// so the address still ends in the file's name and extension.
type FileSigner struct {
	key []byte
}

// NewFileSigner derives the signing key from the service's secret; a signer
// without a secret signs nothing and accepts nothing.
func NewFileSigner(secret string) FileSigner {
	if secret == "" {
		return FileSigner{}
	}
	return FileSigner{key: hmacSHA256([]byte(secret), "panda-wiki/static-file/v1")}
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func (s FileSigner) mac(key string, expires int64) string {
	return hex.EncodeToString(hmacSHA256(s.key, fmt.Sprintf("file\n%d\n%s", expires, key)))
}

// Sign returns key with a signature for it in front, valid until expires.
func (s FileSigner) Sign(key string, expires time.Time) string {
	if len(s.key) == 0 {
		return key
	}
	return fmt.Sprintf("sig-%d-%s/%s", expires.Unix(), s.mac(key, expires.Unix()), key)
}

var (
	fileSignatureSegment = regexp.MustCompile(`^sig-([0-9]{1,12})-([0-9a-f]{64})/`)
	fileSignatureAny     = regexp.MustCompile(`sig-[0-9]{1,12}-[0-9a-f]{64}`)
)

// Split takes the signature off a requested key. signed is false when there
// is none; valid tells whether it is a current signature of rest.
func (s FileSigner) Split(key string, now time.Time) (rest string, signed, valid bool) {
	m := fileSignatureSegment.FindStringSubmatch(key)
	if m == nil {
		return key, false, false
	}
	rest = strings.TrimPrefix(key, m[0])
	expires, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || len(s.key) == 0 || now.Unix() > expires {
		return rest, true, false
	}
	return rest, true, hmac.Equal([]byte(m[2]), []byte(s.mac(rest, expires)))
}

// SessionToken derives the attachment cookie of an admin-console login from
// its bearer token: the same login always gets the same cookie, and the
// cookie does not reveal the token.
func (s FileSigner) SessionToken(bearer string) string {
	if len(s.key) == 0 || bearer == "" {
		return ""
	}
	return hex.EncodeToString(hmacSHA256(s.key, "session\n"+bearer))
}

// RedactFileSignatures masks signatures in text that goes to logs, errors or
// imported content.
func RedactFileSignatures(text string) string {
	if !strings.Contains(text, "sig-") {
		return text
	}
	return fileSignatureAny.ReplaceAllString(text, "sig-***")
}
