package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// ---------- sessions ----------

// The __Host- prefix makes browsers refuse the cookie unless it is Secure and host-only.
func (s *server) cookieName() string {
	if s.cfg.Production() {
		return "__Host-session"
	}
	return "session"
}

func (s *server) setSession(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: s.cfg.Production(), SameSite: http.SameSiteLaxMode})
}

func (s *server) signedIn(r *http.Request) (bool, error) {
	c, err := r.Cookie(s.cookieName())
	if err != nil || c.Value == "" {
		return false, nil
	}
	return s.store.SessionValid(r.Context(), c.Value)
}

func (s *server) requireAdmin(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.signedIn(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	})
}

type loginPage struct {
	Reset                              bool
	Email, Error, Notice, TurnstileKey string
	MinPassword                        int
}

func (s *server) renderLogin(w http.ResponseWriter, r *http.Request, status int, p loginPage) {
	p.TurnstileKey, p.MinPassword = s.cfg.TurnstileKey, minPassword
	s.render(w, r, status, "login", "", p)
}

func (s *server) showLogin(w http.ResponseWriter, r *http.Request) {
	if ok, _ := s.signedIn(r); ok {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	p := loginPage{}
	if r.URL.Query().Has("ready") {
		p.Notice = "Senha criada. Agora é só entrar."
	}
	s.renderLogin(w, r, http.StatusOK, p)
}

func (s *server) showPassword(w http.ResponseWriter, r *http.Request) {
	s.renderLogin(w, r, http.StatusOK, loginPage{Reset: true})
}

func normalEmail(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	a, err := mail.ParseAddress(v)
	return v, err == nil && a.Address == v && len(v) <= 254 && strings.Contains(v[strings.LastIndex(v, "@"):], ".")
}

// gate applies the checks shared by the login and password forms.
func (s *server) gate(w http.ResponseWriter, r *http.Request, p *loginPage, account, action string) bool {
	ip := s.clientIP(r)
	if !s.loginLimit.Allow(ip) || !s.accountLimit.Allow(account) {
		slog.Warn("login rate limited", "ip", ip, "action", action)
		p.Error = "Muitas tentativas. Espere alguns minutos e tente de novo."
		s.renderLogin(w, r, http.StatusTooManyRequests, *p)
		return false
	}
	human, err := s.human(r.Context(), r, action)
	if err != nil {
		slog.Error("turnstile", "error", err)
	}
	if !human {
		p.Error = "Não conseguimos confirmar que você não é um robô. Tente de novo."
		s.renderLogin(w, r, http.StatusForbidden, *p)
		return false
	}
	return true
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	email, ok := normalEmail(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	p := loginPage{Email: clean(r.PostFormValue("email"), 254)}
	switch {
	case !ok:
		p.Error = "Digite o seu e-mail completo."
	case password == "":
		p.Error = "Digite a sua senha."
	}
	if p.Error != "" {
		s.renderLogin(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if !s.gate(w, r, &p, "login:"+email, "login") {
		return
	}
	id, hash, err := s.store.Admin(r.Context(), email)
	if errors.Is(err, errNotFound) {
		hash = dummyHash()
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	match := len(password) <= 4*maxPassword && checkPassword(hash, password)
	if !match || err != nil {
		slog.Warn("login failed", "ip", s.clientIP(r))
		p.Error = "E-mail ou senha não conferem. Tente de novo."
		s.renderLogin(w, r, http.StatusUnauthorized, p)
		return
	}
	token, err := s.store.NewSession(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	slog.Info("login", "admin", id, "ip", s.clientIP(r))
	s.setSession(w, token, int(sessionLifetime.Seconds()))
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

// setPassword creates the couple's login, or resets a forgotten password, for
// whoever knows the SETUP_CODE secret.
func (s *server) setPassword(w http.ResponseWriter, r *http.Request) {
	email, ok := normalEmail(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	size := utf8.RuneCountInString(password)
	p := loginPage{Reset: true, Email: clean(r.PostFormValue("email"), 254)}
	switch {
	case s.cfg.SetupCode == "":
		p.Error = "A criação de senha está desligada neste site."
	case !ok:
		p.Error = "Digite o seu e-mail completo."
	case size < minPassword || size > maxPassword:
		p.Error = fmt.Sprintf("A senha precisa ter de %d a %d caracteres.", minPassword, maxPassword)
	case strings.EqualFold(password, email):
		p.Error = "A senha não pode ser igual ao e-mail."
	}
	if p.Error != "" {
		s.renderLogin(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if !s.gate(w, r, &p, "setup", "password") {
		return
	}
	got, want := sha256.Sum256([]byte(strings.TrimSpace(r.PostFormValue("code")))), sha256.Sum256([]byte(s.cfg.SetupCode))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		slog.Warn("wrong setup code", "ip", s.clientIP(r))
		p.Error = "O código de acesso não confere."
		s.renderLogin(w, r, http.StatusUnauthorized, p)
		return
	}
	if err := s.store.SetPassword(r.Context(), email, hashPassword(password)); err != nil {
		s.fail(w, r, err)
		return
	}
	slog.Info("password set", "ip", s.clientIP(r))
	http.Redirect(w, r, "/admin/login?ready=1", http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(s.cookieName()); err == nil {
		if err := s.store.EndSession(r.Context(), c.Value); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.setSession(w, "", -1)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

// ---------- panel ----------

type tab struct {
	Name, URL string
	On        bool
}

type filterButton struct {
	Key, Name string
	Count     int
	On        bool
}

type groupCard struct {
	group
	Info, Link, LinkBase string
}

type buffetRow struct{ Name, Group, Diet string }

type undoBar struct {
	Kind, Name string
	ID         int64
}

type adminPage struct {
	View                string
	Tabs                []tab
	Couple              string
	Deadline, Remaining string

	Total                     string
	Yes, No, Missing          int
	YesPct, NoPct, MissingPct string
	Filter                    string
	Filters                   []filterButton
	Groups                    []groupCard
	Undo                      *undoBar
	MaxMessage                int
	Error                     string

	Buffet     []buffetRow
	BuffetNote string
	BuffetText string

	Settings                   settings
	ReceptionNote              string
	MusicError                 string
	MaxMusic                   int
	MusicMinutes, MusicSeconds int
	PhotoError                 string
	MaxPhotoSide               int
	Verses                     []verse
	MaxVerses                  int
	MaxVerseText               int
}

// adminPage loads what every tab needs: settings, groups and the answer counts.
func (s *server) adminPage(r *http.Request, view string) (p adminPage, groups []group, err error) {
	c, err := s.store.Settings(r.Context())
	if err != nil {
		return p, nil, err
	}
	groups, err = s.store.Groups(r.Context())
	if err != nil {
		return p, nil, err
	}
	d := deadlineAt(c.Deadline, s.now())
	p = adminPage{View: view, Settings: c, Deadline: d.Text, Remaining: d.Remaining, Couple: "Convidados, prazos e detalhes do convite"}
	if c.Bride != "" && c.Groom != "" {
		p.Couple = c.Bride + " e " + c.Groom
	}
	p.Tabs = []tab{{"Convidados", "/admin", view == "guests"}, {"Lista do buffet", "/admin/buffet", view == "buffet"}, {"Configurações", "/admin/settings", view == "settings"}}
	total := 0
	for _, g := range groups {
		for _, x := range g.Guests {
			total++
			switch x.Answer {
			case "yes":
				p.Yes++
			case "no":
				p.No++
			default:
				p.Missing++
			}
		}
	}
	pct := func(n int) string { return fmt.Sprintf("%.2f%%", 100*float64(n)/float64(max(total, 1))) }
	p.YesPct, p.NoPct, p.MissingPct = pct(p.Yes), pct(p.No), pct(p.Missing)
	p.Total = plural(p.Yes, "pessoa confirmada", "pessoas confirmadas") + " de " + plural(total, "convidado", "convidados")
	p.Filters = []filterButton{{Key: "all", Name: "Todos", Count: total}, {Key: "yes", Name: "Vão", Count: p.Yes}, {Key: "no", Name: "Não vão", Count: p.No}, {Key: "none", Name: "Sem resposta", Count: p.Missing}}
	return p, groups, nil
}

func validFilter(v string) string {
	switch v {
	case "yes", "no", "none":
		return v
	}
	return "all"
}

func (s *server) origin(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	return "http://" + r.Host
}

func (s *server) showGuests(w http.ResponseWriter, r *http.Request) {
	p, groups, err := s.adminPage(r, "guests")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	p.Filter, p.MaxMessage = validFilter(q.Get("filter")), maxMessage
	for i := range p.Filters {
		p.Filters[i].On = p.Filters[i].Key == p.Filter
	}
	for _, g := range groups {
		answered, shown := 0, []guest(nil)
		for _, x := range g.Guests {
			if x.Answer != "" {
				answered++
			}
			if p.Filter == "all" || x.Answer == p.Filter || (p.Filter == "none" && x.Answer == "") {
				shown = append(shown, x)
			}
		}
		if p.Filter != "all" && len(shown) == 0 {
			continue
		}
		card := groupCard{group: g, Info: "Adicione as pessoas deste grupo", Link: s.origin(r) + "/i/" + g.Token, LinkBase: s.origin(r) + "/i/"}
		if n := len(g.Guests); n > 0 {
			verb := "responderam"
			if answered == 1 {
				verb = "respondeu"
			}
			card.Info = fmt.Sprintf("%d de %d %s", answered, n, verb)
		}
		card.Guests = shown
		p.Groups = append(p.Groups, card)
	}
	if kind, id, ok := parseUndo(q.Get("undo")); ok {
		name, err := s.store.DeletedName(r.Context(), kind, id)
		if err == nil {
			p.Undo = &undoBar{kind, name, id}
		} else if !errors.Is(err, sql.ErrNoRows) {
			s.fail(w, r, err)
			return
		}
	}
	if q.Has("full") {
		p.Error = "Este limite já foi atingido. Exclua alguém antes de adicionar."
	}
	s.render(w, r, http.StatusOK, "admin", "", p)
}

func parseUndo(v string) (kind string, id int64, ok bool) {
	kind, num, found := strings.Cut(v, "-")
	id, err := strconv.ParseInt(num, 10, 64)
	return kind, id, found && err == nil && (kind == "group" || kind == "guest")
}

func (s *server) showBuffet(w http.ResponseWriter, r *http.Request) {
	p, groups, err := s.adminPage(r, "buffet")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	diets := 0
	for _, g := range groups {
		for _, x := range g.Guests {
			if x.Answer != "yes" {
				continue
			}
			if x.Diet != "" {
				diets++
			}
			p.Buffet = append(p.Buffet, buffetRow{x.Name, g.Name, x.Diet})
		}
	}
	order := collate.New(language.BrazilianPortuguese)
	sort.SliceStable(p.Buffet, func(i, j int) bool { return order.CompareString(p.Buffet[i].Name, p.Buffet[j].Name) < 0 })

	if diets > 0 {
		p.BuffetNote = plural(diets, "pessoa tem", "pessoas têm") + " restrição alimentar. "
	}
	switch p.Missing {
	case 0:
		p.BuffetNote += "Todo mundo já respondeu."
	case 1:
		p.BuffetNote += "Ainda falta 1 resposta, então esse número pode subir."
	default:
		p.BuffetNote += fmt.Sprintf("Ainda faltam %d respostas, então esse número pode subir.", p.Missing)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Confirmados: %d\n", p.Yes)
	for i, x := range p.Buffet {
		fmt.Fprintf(&b, "\n%d. %s", i+1, x.Name)
		if x.Diet != "" {
			fmt.Fprintf(&b, " (%s)", x.Diet)
		}
	}
	p.BuffetText = b.String()
	s.render(w, r, http.StatusOK, "admin", "", p)
}

func (s *server) showSettings(w http.ResponseWriter, r *http.Request) {
	p, _, err := s.adminPage(r, "settings")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Verses, err = s.store.Verses(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	p.MusicMinutes, p.MusicSeconds = p.Settings.MusicStart/60, p.Settings.MusicStart%60
	p.MaxMusic, p.MaxPhotoSide, p.MaxVerses, p.MaxVerseText = maxMusic, maxPhotoSide, maxVerses, maxVerseText
	if r.URL.Query().Has("photo") {
		p.PhotoError = "Não conseguimos usar essa foto. Escolha outra, em JPG ou PNG."
	}
	switch r.URL.Query().Get("music") {
	case "type":
		p.MusicError = "Esse arquivo não é MP3 nem M4A. Escolha outro."
	case "big":
		p.MusicError = "Esse arquivo passa de 20 MB. Escolha um menor."
	}
	p.ReceptionNote = "Se a hora da recepção ficar em branco, o convite mostra 2 horas depois da cerimônia."
	if v, ok := p.Settings.ReceptionClock(); ok {
		p.ReceptionNote = "O convite mostra a recepção às " + v + "."
		if p.Settings.ReceptionTime == "" {
			p.ReceptionNote = "O convite mostra a recepção às " + v + ", 2 horas depois da cerimônia. Para mudar, preencha a hora da recepção."
		}
	}
	s.render(w, r, http.StatusOK, "admin", "", p)
}

func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	text := func(name string) string { return clean(r.PostFormValue(name), 120) }
	c.Bride, c.Groom, c.Ceremony, c.Reception = text("bride"), text("groom"), text("ceremony"), text("reception")
	if v := text("city"); v != "" { // the city can change but never be empty
		c.City = v
	}
	if v := r.PostFormValue("date"); v == "" {
		c.Date = ""
	} else if _, ok := parseDate(v); ok {
		c.Date = v
	}
	if v := r.PostFormValue("time"); v == "" {
		c.Time = ""
	} else if _, ok := clock(v, 0); ok {
		c.Time = v
	}
	if r.PostForm.Has("reception_time") { // a page opened before this field existed must not clear it
		if v := r.PostFormValue("reception_time"); v == "" {
			c.ReceptionTime = ""
		} else if _, ok := clock(v, 0); ok {
			c.ReceptionTime = v
		}
	}
	if v := r.PostFormValue("deadline"); v != "" { // the deadline can change but never be empty
		if _, ok := parseDate(v); ok {
			c.Deadline = v
		}
	}
	if err := s.store.SaveSettings(r.Context(), c); err != nil {
		s.fail(w, r, err)
		return
	}
	slog.Info("settings saved")
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// ---------- guest list actions ----------

// back returns to the guest list keeping the active filter.
func back(w http.ResponseWriter, r *http.Request, extra ...string) {
	q := url.Values{}
	if f := validFilter(r.PostFormValue("filter")); f != "all" {
		q.Set("filter", f)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	to := "/admin"
	if len(q) > 0 {
		to += "?" + q.Encode()
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// finish maps a store result to a response. Acting on something already gone just refreshes the list.
func (s *server) finish(w http.ResponseWriter, r *http.Request, err error, extra ...string) {
	switch {
	case errors.Is(err, errLimit):
		back(w, r, "full", "1")
	case errors.Is(err, errNotFound):
		back(w, r)
	case err != nil:
		s.fail(w, r, err)
	default:
		back(w, r, extra...)
	}
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id // 0 never matches a row
}

func (s *server) addGroup(w http.ResponseWriter, r *http.Request) {
	name := clean(r.PostFormValue("name"), 80)
	if name == "" {
		back(w, r)
		return
	}
	_, err := s.store.AddGroup(r.Context(), name)
	r.PostForm.Del("filter") // a new, empty group would be hidden by any filter
	s.finish(w, r, err)
}

func (s *server) renameGroup(w http.ResponseWriter, r *http.Request) {
	name := clean(r.PostFormValue("name"), 80)
	if name == "" {
		back(w, r)
		return
	}
	s.finish(w, r, s.store.RenameGroup(r.Context(), pathID(r), name))
}

func (s *server) addGuest(w http.ResponseWriter, r *http.Request) {
	name := clean(r.PostFormValue("name"), 80)
	if name == "" {
		back(w, r)
		return
	}
	_, err := s.store.AddGuest(r.Context(), pathID(r), name)
	s.finish(w, r, err)
}

func (s *server) setAnswer(w http.ResponseWriter, r *http.Request) {
	answer := r.PostFormValue("answer")
	if answer != "" && answer != "yes" && answer != "no" {
		back(w, r)
		return
	}
	s.finish(w, r, s.store.SetAnswer(r.Context(), pathID(r), answer))
}

func (s *server) setMessage(w http.ResponseWriter, r *http.Request) {
	s.finish(w, r, s.store.SetMessage(r.Context(), pathID(r), cleanLines(r.PostFormValue("message"), maxMessage, 6)))
}

func (s *server) deleteEntry(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, remove := pathID(r), s.store.DeleteGuest
		if kind == "group" {
			remove = s.store.DeleteGroup
		}
		err := remove(r.Context(), id)
		slog.Info("entry deleted", "kind", kind, "id", id, "ok", err == nil)
		s.finish(w, r, err, "undo", kind+"-"+strconv.FormatInt(id, 10))
	}
}

func (s *server) restoreEntry(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		restore := s.store.RestoreGuest
		if kind == "group" {
			restore = s.store.RestoreGroup
		}
		s.finish(w, r, restore(r.Context(), pathID(r)))
	}
}
