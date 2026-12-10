package server

import (
	"io"
	"mime"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
)

const (
	contentProto = "application/x-protobuf"
	contentJSON  = "application/json"
	maxBodyBytes = 64 << 10
)

var jsonOut = protojson.MarshalOptions{UseProtoNames: false, EmitUnpopulated: false}

func isJSON(contentType string) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	return mt == contentJSON
}

// decode reads a request body as protobuf or JSON according to its Content-Type.
func decode(r *http.Request, msg proto.Message) error {
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	if err != nil {
		return apierr.Invalid("request body too large or unreadable")
	}
	ct := r.Header.Get("Content-Type")
	switch {
	case isJSON(ct):
		err = protojson.Unmarshal(body, msg)
	case strings.HasPrefix(ct, contentProto):
		err = proto.Unmarshal(body, msg)
	default:
		return apierr.Invalid("Content-Type must be %s or %s", contentProto, contentJSON)
	}
	if err != nil {
		return apierr.Invalid("malformed request body")
	}
	return nil
}

// responseJSON picks the response encoding: Accept when it names one, else the request's.
func responseJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	switch {
	case strings.Contains(accept, contentProto):
		return false
	case strings.Contains(accept, contentJSON):
		return true
	}
	return isJSON(r.Header.Get("Content-Type"))
}

func write(w http.ResponseWriter, r *http.Request, status int, msg proto.Message) {
	var body []byte
	var err error
	if responseJSON(r) {
		w.Header().Set("Content-Type", contentJSON)
		body, err = jsonOut.Marshal(msg)
	} else {
		w.Header().Set("Content-Type", contentProto)
		body, err = proto.Marshal(msg)
	}
	if err != nil {
		http.Error(w, "encoding failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

var statusByCode = map[litecomv1.ErrorCode]int{
	litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED: http.StatusUnauthorized,
	litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN:       http.StatusForbidden,
	litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND:       http.StatusNotFound,
	litecomv1.ErrorCode_ERROR_CODE_INVALID:         http.StatusBadRequest,
	litecomv1.ErrorCode_ERROR_CODE_CONFLICT:        http.StatusConflict,
	litecomv1.ErrorCode_ERROR_CODE_RATE_LIMITED:    http.StatusTooManyRequests,
	litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE:     http.StatusServiceUnavailable,
}

// writeErr sends a client-safe error; anything else is logged and reported as unavailable.
func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	e := apierr.As(err)
	if e == nil {
		s.log.Error("request failed", "path", r.URL.Path, "error", err)
		e = apierr.New(litecomv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "internal error; try again")
	}
	status, ok := statusByCode[e.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	write(w, r, status, &litecomv1.Error{Code: e.Code, Message: e.Message})
}
