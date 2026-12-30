package main

import (
	"errors"
	"net/http"
	"strings"
)

const (
	maxVerses    = 6
	maxVerseText = 400
	verseSlots   = 3 // beside the photo, after the reception and before the RSVP
)

type verse struct {
	ID        int64
	Ref, Text string
	Align     string // "left", "center" or "right"
}

func readVerse(r *http.Request) verse {
	v := verse{ID: pathID(r), Ref: clean(r.PostFormValue("ref"), 60), Align: r.PostFormValue("align")}
	// The invitation adds the quotation marks.
	v.Text = strings.TrimSpace(strings.Trim(cleanLines(r.PostFormValue("text"), maxVerseText, 8), `"“”`))
	if v.Align != "left" && v.Align != "right" {
		v.Align = "center"
	}
	return v
}

func (s *server) addVerse(w http.ResponseWriter, r *http.Request) {
	if v := readVerse(r); v.Text != "" {
		s.versesDone(w, r, s.store.AddVerse(r.Context(), v))
		return
	}
	s.versesDone(w, r, nil)
}

func (s *server) saveVerse(w http.ResponseWriter, r *http.Request) {
	if v := readVerse(r); v.Text != "" {
		s.versesDone(w, r, s.store.SaveVerse(r.Context(), v))
		return
	}
	s.versesDone(w, r, nil)
}

func (s *server) deleteVerse(w http.ResponseWriter, r *http.Request) {
	s.versesDone(w, r, s.store.DeleteVerse(r.Context(), pathID(r)))
}

func (s *server) versesDone(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil && !errors.Is(err, errNotFound) && !errors.Is(err, errLimit) {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// placeVerses spreads the verses over the invitation, one place at a time.
func placeVerses(all []verse) (places [verseSlots][]verse) {
	for i, v := range all {
		places[i%verseSlots] = append(places[i%verseSlots], v)
	}
	return
}
