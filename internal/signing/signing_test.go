package signing_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/dankennedy/litecom/internal/signing"
)

func TestSignAndVerify(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	r, _ := http.NewRequest("POST", "http://x", nil)
	body := []byte("command=%2Fdeploy&text=prod")
	signing.Sign(r, "secret", now, body)
	if !signing.Verify(r.Header, "secret", body, now.Add(time.Minute)) {
		t.Fatal("valid signature rejected")
	}
	for name, ok := range map[string]bool{
		"wrong secret": signing.Verify(r.Header, "other", body, now),
		"changed body": signing.Verify(r.Header, "secret", []byte("command=%2Fdeploy&text=dev"), now),
		"replayed":     signing.Verify(r.Header, "secret", body, now.Add(10*time.Minute)),
	} {
		if ok {
			t.Fatalf("%s: accepted", name)
		}
	}
}
