package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/apierr"
	"github.com/dankennedy/litecom/internal/avatar"
	"github.com/dankennedy/litecom/internal/store"
)

func (s *Server) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	images, err := avatar.Process(http.MaxBytesReader(w, r.Body, avatar.MaxUploadBytes+1))
	switch {
	case errors.Is(err, avatar.ErrTooLarge), errors.Is(err, avatar.ErrUnsupported):
		s.writeErr(w, r, apierr.Invalid("%s", err.Error()))
		return
	case err != nil:
		s.writeErr(w, r, apierr.Invalid("could not read the image"))
		return
	}
	// Blobs are written under the next version before the user record points at them, so a reader
	// never sees a version whose images do not exist yet.
	key := fmt.Sprintf("avatars/%d/v%d", u.ID, u.AvatarVersion+1)
	for size, png := range images {
		if err := s.blobs.Put(r.Context(), fmt.Sprintf("%s-%d.png", key, size), png); err != nil {
			s.writeErr(w, r, err)
			return
		}
	}
	s.setAvatar(w, r, u, key)
}

func (s *Server) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.setAvatar(w, r, u, "")
}

func (s *Server) setAvatar(w http.ResponseWriter, r *http.Request, u store.User, key string) {
	updated, err := s.store.SetAvatar(r.Context(), u.ID, key)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if u.AvatarKey != "" {
		if err := s.blobs.DeletePrefix(r.Context(), u.AvatarKey); err != nil {
			s.log.Warn("could not delete old avatar", "user_id", u.ID, "error", err)
		}
	}
	if s.chat != nil {
		s.chat.UserUpdated(updated)
	}
	write(w, r, http.StatusOK, &litecomv1.AvatarResponse{User: userProto(updated)})
}

// getAvatar serves a user's avatar, or their identicon. Requests naming the current version are
// cacheable forever, because any change bumps the version and so the URL.
func (s *Server) getAvatar(w http.ResponseWriter, r *http.Request) {
	if _, err := s.auth.Authenticate(r.Context(), bearerToken(r)); err != nil {
		s.writeErr(w, r, err)
		return
	}
	userID, err := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	size, err := strconv.Atoi(r.PathValue("size"))
	if err != nil || (size != 64 && size != 256) {
		http.Error(w, "size must be 64 or 256", http.StatusBadRequest)
		return
	}
	u, err := s.store.UserByID(r.Context(), userID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.writeErr(w, r, err)
		return
	}
	var png []byte
	if u.AvatarKey == "" {
		png = avatar.Identicon(u.ID, size)
	} else if png, err = s.blobs.Get(r.Context(), fmt.Sprintf("%s-%d.png", u.AvatarKey, size)); err != nil {
		s.log.Error("avatar blob missing", "user_id", u.ID, "key", u.AvatarKey, "error", err)
		png = avatar.Identicon(u.ID, size)
	}
	etag := fmt.Sprintf(`"v%d"`, u.AvatarVersion)
	w.Header().Set("ETag", etag)
	if r.URL.Query().Get("v") == strconv.FormatInt(u.AvatarVersion, 10) {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(png)
}
