package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxMusic     = 20 << 20
	musicTimeout = 10 * time.Minute // phones on a slow network need longer than a normal page
)

var errMusicType = errors.New("not an MP3 or M4A file")

// musicExt recognises the two formats every browser plays, by content and not by name alone.
func musicExt(head []byte, name string) string {
	switch {
	case bytes.HasPrefix(head, []byte("ID3")), len(head) > 1 && head[0] == 0xFF && head[1]&0xE6 == 0xE2:
		return ".mp3"
	case len(head) > 8 && string(head[4:8]) == "ftyp" && strings.EqualFold(filepath.Ext(name), ".m4a"):
		return ".m4a"
	}
	return ""
}

func (s *server) serveMusic(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	contentType := "audio/mpeg"
	if strings.HasSuffix(c.MusicFile, ".m4a") {
		contentType = "audio/mp4"
	}
	s.serveUpload(w, r, c.MusicFile, contentType)
}

// serveUpload sends the file in use and nothing else from the data folder.
// It supports range requests, which Safari needs to play audio at all.
func (s *server) serveUpload(w http.ResponseWriter, r *http.Request, file, contentType string) {
	if file == "" || r.PathValue("file") != file {
		s.notFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.cfg.DataDir, file))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(musicTimeout))
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // the name changes with the content
	w.Header().Set("ETag", `"`+strings.TrimSuffix(file, filepath.Ext(file))+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
}

func (s *server) uploadMusic(w http.ResponseWriter, r *http.Request) {
	control := http.NewResponseController(w)
	control.SetReadDeadline(time.Now().Add(musicTimeout))
	control.SetWriteDeadline(time.Now().Add(musicTimeout + time.Minute))
	name, file, err := s.receiveMusic(r)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		http.Redirect(w, r, "/admin/settings?music=big", http.StatusSeeOther)
		return
	case errors.Is(err, errMusicType):
		http.Redirect(w, r, "/admin/settings?music=type", http.StatusSeeOther)
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.replaceMusic(w, r, name, file)
}

func (s *server) deleteMusic(w http.ResponseWriter, r *http.Request) { s.replaceMusic(w, r, "", "") }

func (s *server) replaceMusic(w http.ResponseWriter, r *http.Request, name, file string) {
	old, err := s.store.SetMusic(r.Context(), name, file)
	s.uploadDone(w, r, old, file, err)
}

// musicOptions sets where the music starts and whether it repeats from there.
func (s *server) musicOptions(w http.ResponseWriter, r *http.Request) {
	part := func(name string) int {
		n, _ := strconv.Atoi(r.PostFormValue(name)) // empty means 0
		return min(max(n, 0), 59)
	}
	if err := s.store.SetMusicOptions(r.Context(), 60*part("minutes")+part("seconds"), r.PostFormValue("loop") != ""); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// uploadDone removes the file that was replaced and goes back to the settings.
func (s *server) uploadDone(w http.ResponseWriter, r *http.Request, old, file string, err error) {
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if old != "" && old != file {
		if err := os.Remove(filepath.Join(s.cfg.DataDir, old)); err != nil {
			slog.Error("remove old upload", "error", err)
		}
	}
	slog.Info("upload changed", "old", old, "new", file)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// receiveMusic streams the upload to the data folder, so a big file never sits in memory.
func (s *server) receiveMusic(r *http.Request) (name, file string, err error) {
	form, err := r.MultipartReader()
	if err != nil {
		return "", "", errMusicType
	}
	part, err := form.NextPart()
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = errMusicType
		}
		return "", "", err
	}
	name = clean(part.FileName(), 120)
	head := make([]byte, 12)
	n, err := io.ReadFull(part, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", "", err
	}
	ext := musicExt(head[:n], name)
	if ext == "" {
		return "", "", errMusicType
	}
	tmp, err := os.CreateTemp(s.cfg.DataDir, "upload-*")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(tmp.Name()) // does nothing after the rename
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, sum), io.MultiReader(bytes.NewReader(head[:n]), part))
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", "", err
	}
	file = "music-" + hex.EncodeToString(sum.Sum(nil)[:12]) + ext
	return name, file, os.Rename(tmp.Name(), filepath.Join(s.cfg.DataDir, file))
}
