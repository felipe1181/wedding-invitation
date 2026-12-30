package main

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type invitationPage struct {
	Title, BaseURL, Path, TurnstileKey string

	Bride, Groom                           string
	Weekday, Month, Day, Year, Time        string
	City, CityName                         string
	CeremonyAddress, ReceptionAddress      string
	Ceremony, CeremonyMap, CeremonyEmbed   string
	Reception, ReceptionMap, ReceptionTime string
	ReceptionEmbed                         string
	ShortDate                              string
	Music                                  string
	MusicStart                             int
	MusicLoop                              bool
	Photo, PhotoFocus                      string
	Verses                                 [verseSlots][]verse
	Open                                   bool
	Reminder                               string // the deadline on the first screen, for who has not answered
	Soon                                   bool
	Deadline, Remaining                    string

	Step      string // "form", "thanks" or "closed"
	Family    string // empty on a guest's own link
	Person    string // the guest who owns the link
	Message   string
	Guests    []guest
	Attending bool
	Error     string
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func mapQuery(place, city string) string {
	if place != "" {
		city = place + ", " + city
	}
	return url.QueryEscape(city)
}

func mapURL(place, city string) string {
	return "https://www.google.com/maps/search/?api=1&query=" + mapQuery(place, city)
}

// mapEmbedURL is Google's free embed, which needs no API key.
func mapEmbedURL(place, city string) string {
	return "https://www.google.com/maps?output=embed&hl=pt-BR&z=16&q=" + mapQuery(place, city)
}

func (s *server) invitationPage(c settings, verses []verse, g group) invitationPage {
	d := deadlineAt(c.Deadline, s.now())
	p := invitationPage{
		Title: "Convite de casamento", BaseURL: s.cfg.BaseURL, Path: "/i/" + g.Token, TurnstileKey: s.cfg.TurnstileKey,
		Bride: or(c.Bride, "Noiva"), Groom: or(c.Groom, "Noivo"),
		Weekday: "Dia", Month: "Mês", Day: "00", Year: "2027", Time: "Às 00h00", ReceptionTime: "Às 00h00",
		ShortDate: "No mesmo dia, 2 horas depois da cerimônia",
		City:      c.City, CityName: cityName(c.City),
		Ceremony: or(c.Ceremony, "[Local da cerimônia]"), CeremonyMap: mapURL(c.Ceremony, c.City), CeremonyEmbed: mapEmbedURL(c.Ceremony, c.City),
		Reception: or(c.Reception, "[Local da recepção]"), ReceptionMap: mapURL(c.Reception, c.City), ReceptionEmbed: mapEmbedURL(c.Reception, c.City),
		Open: !d.Closed, Deadline: d.Text, Remaining: d.Remaining,
		Family: g.Name, Guests: g.Guests, Step: "form",
		Verses: placeVerses(verses),
	}
	if g.Personal {
		p.Person, p.Message = g.Guests[0].Name, g.Guests[0].Message
	}
	p.Ceremony, p.CeremonyAddress = splitPlace(p.Ceremony)
	p.Reception, p.ReceptionAddress = splitPlace(p.Reception)
	if c.Bride != "" && c.Groom != "" {
		p.Title = "Casamento de " + c.Bride + " e " + c.Groom
	}
	if c.Photo != "" {
		p.Photo, p.PhotoFocus = "/photo/"+c.Photo, c.PhotoFocus
	}
	if c.MusicFile != "" {
		p.Music, p.MusicStart, p.MusicLoop = "/music/"+c.MusicFile, c.MusicStart, c.MusicLoop
	}
	if c.ReceptionTime != "" {
		p.ShortDate = "No mesmo dia da cerimônia"
	}
	if t, ok := parseDate(c.Date); ok {
		p.Weekday = trimWeekday(weekdays[t.Weekday()])
		p.Month, p.Day, p.Year = months[t.Month()-1], t.Format("02"), strconv.Itoa(t.Year())
		p.ShortDate = shortDate(t)
	}
	if v, ok := clock(c.Time, 0); ok {
		p.Time = "Às " + v
	}
	if v, ok := c.ReceptionClock(); ok {
		p.ReceptionTime = "Às " + v
	}
	answered := len(g.Guests) > 0
	for _, x := range g.Guests {
		answered = answered && x.Answer != ""
		p.Attending = p.Attending || x.Answer == "yes"
	}
	if d.Closed {
		p.Step = "closed"
	} else if answered {
		p.Step = "thanks"
	}
	if p.Step == "form" && len(g.Guests) > 0 {
		day, _, _ := strings.Cut(d.Text, " de 2") // the year is already next to the wedding date
		p.Reminder, p.Soon = "Confirme sua presença até "+day, d.Soon
		if d.Soon {
			p.Reminder = d.Remaining + " para confirmar"
		}
	}
	return p
}

func (s *server) loadInvitation(w http.ResponseWriter, r *http.Request) (invitationPage, group, bool) {
	g, err := s.store.GroupByToken(r.Context(), r.PathValue("token"))
	if errors.Is(err, errNotFound) {
		s.message(w, r, http.StatusNotFound, "Convite não encontrado", "Confira se o link está completo ou peça um novo aos noivos.")
		return invitationPage{}, g, false
	}
	var c settings
	var verses []verse
	if err == nil {
		c, err = s.store.Settings(r.Context())
	}
	if err == nil {
		verses, err = s.store.Verses(r.Context())
	}
	if err != nil {
		s.fail(w, r, err)
		return invitationPage{}, g, false
	}
	return s.invitationPage(c, verses, g), g, true
}

// renderInvitation answers with only the RSVP block when the page script asks for it.
func (s *server) renderInvitation(w http.ResponseWriter, r *http.Request, status int, p invitationPage) {
	name := ""
	if r.Header.Get("X-Fragment") != "" {
		name = "rsvp"
	}
	s.render(w, r, status, "invitation", name, p)
}

func (s *server) showInvitation(w http.ResponseWriter, r *http.Request) {
	p, g, ok := s.loadInvitation(w, r)
	if !ok {
		return
	}
	switch {
	case p.Step == "thanks" && r.URL.Query().Has("edit"):
		p.Step = "form"
	case p.Step == "form" && r.URL.Query().Has("sent") && anyAnswer(g.Guests):
		p.Step = "thanks" // some guests may still have no answer
	}
	s.renderInvitation(w, r, http.StatusOK, p)
}

func (s *server) saveRSVP(w http.ResponseWriter, r *http.Request) {
	p, g, ok := s.loadInvitation(w, r)
	if !ok {
		return
	}
	if p.Step == "closed" {
		s.renderInvitation(w, r, http.StatusConflict, p)
		return
	}
	refuse := func(status int, text string) {
		p.Step, p.Error = "form", text
		s.renderInvitation(w, r, status, p)
	}
	if !s.rsvpLimit.Allow(s.clientIP(r)) {
		refuse(http.StatusTooManyRequests, "Muitas tentativas em pouco tempo. Espere alguns minutos e envie de novo.")
		return
	}
	if err := r.ParseForm(); err != nil {
		refuse(http.StatusBadRequest, "Não entendemos a resposta. Tente enviar de novo.")
		return
	}

	var answers []guest
	guests := append([]guest(nil), g.Guests...)
	for i := range guests {
		x := &guests[i]
		id := strconv.FormatInt(x.ID, 10)
		switch a := r.PostForm.Get("answer-" + id); a {
		case "yes":
			x.Answer, x.Diet = a, clean(r.PostForm.Get("diet-"+id), 200)
		case "no":
			x.Answer, x.Diet = a, ""
		default:
			continue
		}
		answers = append(answers, *x)
	}
	p.Guests = guests // keep what was typed if something fails below
	if len(answers) == 0 {
		refuse(http.StatusUnprocessableEntity, "Marque a resposta de pelo menos uma pessoa.")
		return
	}
	human, err := s.human(r.Context(), r, "rsvp")
	if err != nil {
		slog.Error("turnstile", "error", err)
	}
	if !human {
		refuse(http.StatusForbidden, "Não conseguimos confirmar que você não é um robô. Tente enviar de novo.")
		return
	}
	if err := s.store.SaveAnswers(r.Context(), g.ID, answers); err != nil {
		slog.Error("save answers", "error", err)
		refuse(http.StatusInternalServerError, "Não conseguimos salvar agora. Tente de novo em alguns minutos.")
		return
	}
	slog.Info("rsvp saved", "group", g.ID, "answers", len(answers))
	http.Redirect(w, r, p.Path+"?sent=1#presenca", http.StatusSeeOther)
}

func anyAnswer(guests []guest) bool {
	return slices.ContainsFunc(guests, func(x guest) bool { return x.Answer != "" })
}
