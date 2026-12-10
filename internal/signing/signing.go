// Package signing authenticates requests litecom sends to integrations (extension commands and
// outgoing webhooks), in the style of Slack's signing secrets: an HMAC-SHA256 over the version,
// a timestamp and the body, so receivers can reject forged and replayed requests.
package signing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

const (
	HeaderSignature = "X-Litecom-Signature"
	HeaderTimestamp = "X-Litecom-Request-Timestamp"
	// MaxSkew is how old a request may be before a receiver should reject it as a replay.
	MaxSkew = 5 * time.Minute
)

// Signature returns "v1=<hex>" for body sent at ts.
func Signature(secret string, ts time.Time, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v1:" + strconv.FormatInt(ts.Unix(), 10) + ":"))
	mac.Write(body)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Sign sets the signature headers on a request whose body is body.
func Sign(r *http.Request, secret string, now time.Time, body []byte) {
	r.Header.Set(HeaderTimestamp, strconv.FormatInt(now.Unix(), 10))
	r.Header.Set(HeaderSignature, Signature(secret, now, body))
}

// Verify checks a received request's signature and age. Receivers written in Go can use it.
func Verify(h http.Header, secret string, body []byte, now time.Time) bool {
	unix, err := strconv.ParseInt(h.Get(HeaderTimestamp), 10, 64)
	if err != nil {
		return false
	}
	ts := time.Unix(unix, 0)
	if now.Sub(ts) > MaxSkew || ts.Sub(now) > MaxSkew {
		return false
	}
	return hmac.Equal([]byte(h.Get(HeaderSignature)), []byte(Signature(secret, ts, body)))
}
