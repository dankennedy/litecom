package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/avatar"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/store"
)

const previewSide = 360

// previewable lists the image types litecom decodes, by the type sniffed from the bytes.
var previewable = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

func cleanFileName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" {
		name = "file"
	}
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	return name
}

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, s.maxUpload+1))
	if err != nil {
		s.writeErr(w, r, apierr.Invalid("the upload could not be read"))
		return
	}
	if int64(len(data)) > s.maxUpload {
		w.Header().Set("Content-Type", contentJSON)
		write(w, r, http.StatusRequestEntityTooLarge, &litecomv1.Error{Code: litecomv1.ErrorCode_ERROR_CODE_INVALID, Message: fmt.Sprintf("files are limited to %d MB", s.maxUpload>>20)})
		return
	}
	if len(data) == 0 {
		s.writeErr(w, r, apierr.Invalid("the file is empty"))
		return
	}
	idBytes := make([]byte, 16)
	_, _ = rand.Read(idBytes)
	f := store.File{
		ID: hex.EncodeToString(idBytes), UploaderID: u.ID, Name: cleanFileName(r.URL.Query().Get("name")),
		MimeType: http.DetectContentType(data), Size: int64(len(data)), CreatedAt: time.Now(),
	}
	var preview []byte
	if previewable[f.MimeType] {
		if p, width, height, err := avatar.Preview(data, previewSide); err == nil {
			preview, f.Width, f.Height, f.HasPreview = p, width, height, true
		}
	}
	// The record goes first: if writing the blobs fails or the server stops part-way, the record
	// stays unattached and the file sweep removes it and any blobs within a day. Blobs written
	// without a record could never be found again.
	if err := s.store.CreateFile(r.Context(), f); err != nil {
		s.writeErr(w, r, err)
		return
	}
	if preview != nil {
		if err := s.blobs.Put(r.Context(), blob.FileKey(f.ID, "preview"), preview); err != nil {
			s.writeErr(w, r, err)
			return
		}
	}
	if err := s.blobs.Put(r.Context(), blob.FileKey(f.ID, "original"), data); err != nil {
		s.writeErr(w, r, err)
		return
	}
	write(w, r, http.StatusCreated, &litecomv1.UploadFileResponse{File: chat.FileProto(f)})
}

// getFile serves a file to members of the channel it was posted in, or to its uploader before
// it is posted. Only images render inline; everything else downloads, and a sandboxing CSP and
// nosniff stop a browser from running anything uploaded.
func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	f, err := s.store.FileByID(r.Context(), r.PathValue("id"))
	allowed := err == nil && !f.Deleted && ((f.ChannelID == 0 && f.UploaderID == u.ID) || (f.ChannelID != 0 && s.chat.IsMember(f.ChannelID, u.ID)))
	if !allowed {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.writeErr(w, r, err)
			return
		}
		http.NotFound(w, r)
		return
	}
	preview := strings.HasSuffix(r.URL.Path, "/preview")
	if preview && !f.HasPreview {
		http.NotFound(w, r)
		return
	}
	key, mime := blob.FileKey(f.ID, "original"), f.MimeType
	if preview {
		key = blob.FileKey(f.ID, "preview")
		mime = "image/png"
		if f.MimeType == "image/jpeg" {
			mime = "image/jpeg"
		}
	}
	data, err := s.blobs.Get(r.Context(), key)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	disposition := "attachment"
	if previewable[f.MimeType] {
		disposition = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(f.Name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(data)
}
