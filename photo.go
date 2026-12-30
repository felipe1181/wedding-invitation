package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/deepteams/webp"
)

const (
	maxPhoto     = 4 << 20 // the panel shrinks the picture before sending it
	maxPhotoSide = 1600
)

var errPhoto = errors.New("not a JPEG within the size limits")

func (s *server) servePhoto(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.serveUpload(w, r, c.Photo, "image/webp")
}

func (s *server) uploadPhoto(w http.ResponseWriter, r *http.Request) {
	data, err := receivePhoto(r)
	if err != nil {
		http.Redirect(w, r, "/admin/settings?photo=type", http.StatusSeeOther)
		return
	}
	sum := sha256.Sum256(data)
	file := "photo-" + hex.EncodeToString(sum[:12]) + ".webp"
	if err := os.WriteFile(filepath.Join(s.cfg.DataDir, file), data, 0o600); err != nil {
		s.fail(w, r, err)
		return
	}
	s.replacePhoto(w, r, file)
}

func (s *server) deletePhoto(w http.ResponseWriter, r *http.Request) { s.replacePhoto(w, r, "") }

func (s *server) replacePhoto(w http.ResponseWriter, r *http.Request, file string) {
	old, err := s.store.SetPhoto(r.Context(), file)
	s.uploadDone(w, r, old, file, err)
}

// focusPhoto chooses which part of the picture shows when the screen crops it.
func (s *server) focusPhoto(w http.ResponseWriter, r *http.Request) {
	if n, err := strconv.Atoi(r.PostFormValue("focus")); err == nil && n >= 0 && n <= 100 {
		if err := s.store.SetPhotoFocus(r.Context(), n); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// receivePhoto turns the uploaded JPEG into a WebP. Decoding and encoding it again also drops
// everything that is not the picture, such as the place where it was taken.
func receivePhoto(r *http.Request) ([]byte, error) {
	form, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	part, err := form.NextPart()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(part)
	if err != nil {
		return nil, err
	}
	// Check the size before decoding: a huge picture would not fit in this machine's memory.
	c, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if c.Width > maxPhotoSide || c.Height > maxPhotoSide || c.Width < 1 || c.Height < 1 {
		return nil, errPhoto
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	options := webp.DefaultOptions()
	options.Quality = 80
	var out bytes.Buffer
	err = webp.Encode(&out, img, options)
	return out.Bytes(), err
}
