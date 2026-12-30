package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testCode = "test-setup-code-123"

type harness struct {
	*testing.T
	app *server
	url string
}

func start(t *testing.T, change func(*config)) *harness {
	t.Helper()
	st, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{DataDir: t.TempDir(), SetupCode: testCode, ClientIPHeader: "Fly-Client-IP"}
	if change != nil {
		change(&cfg)
	}
	app, err := newServer(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	app.now = func() time.Time { return time.Date(2027, 7, 1, 12, 0, 0, 0, brazil) }
	ts := httptest.NewServer(app.handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return &harness{t, app, ts.URL}
}

func client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func (h *harness) do(c *http.Client, method, path string, form url.Values, headers ...string) (int, string) {
	h.Helper()
	req, _ := http.NewRequest(method, h.url+path, strings.NewReader(form.Encode()))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		h.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (h *harness) family(name string, guests ...string) group {
	h.Helper()
	ctx := context.Background()
	id, err := h.app.store.AddGroup(ctx, name)
	if err != nil {
		h.Fatal(err)
	}
	for _, g := range guests {
		if _, err := h.app.store.AddGuest(ctx, id, g); err != nil {
			h.Fatal(err)
		}
	}
	return h.reload(name)
}

func (h *harness) reload(name string) group {
	h.Helper()
	groups, err := h.app.store.Groups(context.Background())
	if err != nil {
		h.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == name {
			return g
		}
	}
	h.Fatalf("group %q not found", name)
	return group{}
}

func (h *harness) admin() *http.Client {
	h.Helper()
	c := client()
	h.do(c, "POST", "/admin/password", url.Values{"code": {testCode}, "email": {"couple@example.com"}, "password": {"a long password"}})
	if _, body := h.do(c, "POST", "/admin/login", url.Values{"email": {"Couple@example.com"}, "password": {"a long password"}}); !strings.Contains(body, "Novo grupo familiar") {
		h.Fatal("login did not reach the panel")
	}
	return c
}

func key(prefix string, id int64) string { return prefix + "-" + strconv.FormatInt(id, 10) }

func TestRSVPOnlyChangesOwnFamily(t *testing.T) {
	h := start(t, nil)
	a, b := h.family("A", "Ana", "Bia"), h.family("B", "Caio")
	status, body := h.do(client(), "POST", "/i/"+a.Token, url.Values{
		key("answer", a.Guests[0].ID): {"yes"}, key("diet", a.Guests[0].ID): {" <script>x</script>\n vegana "},
		key("answer", a.Guests[1].ID): {"bogus"},
		key("answer", b.Guests[0].ID): {"no"},
	})
	if status != 200 || !strings.Contains(body, "Que alegria ter você!") || strings.Contains(body, "<script>x") {
		t.Fatalf("unexpected answer page: %d", status)
	}
	a, b = h.reload("A"), h.reload("B")
	if a.Guests[0].Answer != "yes" || a.Guests[0].Diet != "<script>x</script> vegana" || a.Guests[1].Answer != "" {
		t.Errorf("family A: %+v", a.Guests)
	}
	if b.Guests[0].Answer != "" {
		t.Error("another family's guest was changed")
	}
	// "no" clears the diet note
	h.do(client(), "POST", "/i/"+a.Token, url.Values{key("answer", a.Guests[0].ID): {"no"}, key("diet", a.Guests[0].ID): {"x"}})
	if g := h.reload("A").Guests[0]; g.Answer != "no" || g.Diet != "" {
		t.Errorf("after no: %+v", g)
	}
}

func TestRSVPClosesAfterDeadline(t *testing.T) {
	h := start(t, nil)
	g := h.family("A", "Ana")
	form := url.Values{key("answer", g.Guests[0].ID): {"yes"}}
	h.app.now = func() time.Time { return time.Date(2027, 7, 16, 0, 0, 1, 0, brazil) }
	if status, body := h.do(client(), "POST", "/i/"+g.Token, form); status != http.StatusConflict || !strings.Contains(body, "encerradas") {
		t.Errorf("late answer: %d", status)
	}
	if h.reload("A").Guests[0].Answer != "" {
		t.Error("late answer was saved")
	}
	h.app.now = func() time.Time { return time.Date(2027, 7, 15, 23, 59, 59, 0, brazil) }
	if status, _ := h.do(client(), "POST", "/i/"+g.Token, form); status != 200 {
		t.Errorf("answer on the last day: %d", status)
	}
}

func TestUnknownAndDeletedLinks(t *testing.T) {
	h := start(t, nil)
	g := h.family("A", "Ana")
	h.app.store.DeleteGroup(context.Background(), g.ID)
	for _, p := range []string{"/i/" + g.Token, "/i/nope", "/i/%27%20OR%201=1--"} {
		if status, body := h.do(client(), "GET", p, nil); status != 404 || strings.Contains(body, "Ana") {
			t.Errorf("%s: %d", p, status)
		}
	}
}

func TestPanelRequiresLogin(t *testing.T) {
	h := start(t, nil)
	g := h.family("A", "Ana")
	c := client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	id := strconv.FormatInt(g.ID, 10)
	for _, r := range [][2]string{{"GET", "/admin"}, {"GET", "/admin/buffet"}, {"GET", "/admin/settings"}, {"POST", "/admin/settings"}, {"POST", "/admin/groups"},
		{"POST", "/admin/groups/" + id + "/delete"}, {"POST", "/admin/groups/" + id + "/restore"}, {"POST", "/admin/groups/" + id + "/guests"},
		{"POST", "/admin/guests/1/answer"}, {"POST", "/admin/guests/1/delete"}, {"POST", "/admin/guests/1/restore"}} {
		if status, body := h.do(c, r[0], r[1], url.Values{"name": {"x"}}, "Cookie", "session=forged"); status != http.StatusSeeOther || strings.Contains(body, "Ana") {
			t.Errorf("%s %s: %d", r[0], r[1], status)
		}
	}
	h.reload("A")
}

func TestLoginAndLogout(t *testing.T) {
	h := start(t, nil)
	c := h.admin()
	for _, f := range []url.Values{{"email": {"couple@example.com"}, "password": {"wrong password"}}, {"email": {"other@example.com"}, "password": {"a long password"}}} {
		if status, body := h.do(client(), "POST", "/admin/login", f); status != 401 || !strings.Contains(body, "E-mail ou senha não conferem") {
			t.Errorf("bad login: %d", status)
		}
	}
	u, _ := url.Parse(h.url)
	cookie := "session=" + c.Jar.Cookies(u)[0].Value
	h.do(c, "POST", "/admin/logout", nil)
	if _, body := h.do(client(), "GET", "/admin", nil, "Cookie", cookie); strings.Contains(body, "Novo grupo familiar") {
		t.Error("the session survived logout")
	}
}

func TestSetupCode(t *testing.T) {
	h := start(t, nil)
	form := url.Values{"code": {"wrong"}, "email": {"a@example.com"}, "password": {"a long password"}}
	if status, _ := h.do(client(), "POST", "/admin/password", form); status != 401 {
		t.Errorf("wrong code: %d", status)
	}
	form.Set("code", testCode)
	form.Set("password", "short")
	if status, _ := h.do(client(), "POST", "/admin/password", form); status != 422 {
		t.Errorf("short password: %d", status)
	}
	off := start(t, func(c *config) { c.SetupCode = "" })
	form = url.Values{"code": {""}, "email": {"a@example.com"}, "password": {"a long password"}}
	if status, _ := off.do(client(), "POST", "/admin/password", form); status != 422 {
		t.Errorf("setup disabled: %d", status)
	}
}

func TestCrossOriginPostsAreBlocked(t *testing.T) {
	h := start(t, nil)
	c := h.admin()
	for _, hd := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Origin", "https://evil.example"}} {
		if status, _ := h.do(c, "POST", "/admin/groups", url.Values{"name": {"Evil"}}, hd...); status != 403 {
			t.Errorf("%v: %d", hd, status)
		}
	}
}

func TestRateLimits(t *testing.T) {
	h := start(t, nil)
	last := 0
	for range 10 {
		last, _ = h.do(client(), "POST", "/admin/login", url.Values{"email": {"a@example.com"}, "password": {"nope"}}, "Fly-Client-IP", "203.0.113.9")
	}
	if last != 429 {
		t.Errorf("login flood: %d", last)
	}
	if status, _ := h.do(client(), "POST", "/admin/login", url.Values{"email": {"b@example.com"}, "password": {"nope"}}, "Fly-Client-IP", "203.0.113.10"); status != 401 {
		t.Errorf("other visitor: %d", status)
	}
	for range 130 {
		last, _ = h.do(client(), "GET", "/", nil, "Fly-Client-IP", "203.0.113.11")
	}
	if last != 429 {
		t.Errorf("page flood: %d", last)
	}
	l := newLimiter(2, time.Hour)
	if !l.Allow("a") || !l.Allow("a") || l.Allow("a") || !l.Allow("b") {
		t.Error("token bucket")
	}
}

func TestTurnstile(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := "rsvp"
		if r.PostFormValue("response") == "from-login" {
			action = "login"
		}
		json.NewEncoder(w).Encode(map[string]any{"success": r.PostFormValue("secret") == "sec" && r.PostFormValue("response") != "bad", "hostname": "localhost", "action": action})
	}))
	h := start(t, func(c *config) { c.TurnstileKey, c.TurnstileSecret, c.host = "key", "sec", "localhost" })
	h.app.turnstileURL = fake.URL
	g := h.family("A", "Ana")
	post := func(token string) int {
		status, _ := h.do(client(), "POST", "/i/"+g.Token, url.Values{key("answer", g.Guests[0].ID): {"yes"}, "cf-turnstile-response": {token}})
		return status
	}
	for token, want := range map[string]int{"": 403, "bad": 403, "from-login": 403, "good": 200} {
		if got := post(token); got != want {
			t.Errorf("token %q: got %d, want %d", token, got, want)
		}
	}
	fake.Close()
	if got := post("good"); got != 403 {
		t.Errorf("Turnstile unreachable must fail closed, got %d", got)
	}
}

func TestSecurityHeadersAndCookies(t *testing.T) {
	h := start(t, func(c *config) { c.BaseURL, c.host = "https://example.com", "example.com" })
	res, err := http.Get(h.url + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") || !strings.Contains(csp, "frame-src https://www.google.com;") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("csp: %s", csp)
	}
	for name, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Strict-Transport-Security": "max-age=31536000", "Cache-Control": "no-store"} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	rec := httptest.NewRecorder()
	h.app.setSession(rec, "x", 60)
	c := rec.Result().Cookies()[0]
	if c.Name != "__Host-session" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie: %+v", c)
	}
}

func TestPanelEditing(t *testing.T) {
	h := start(t, nil)
	c := h.admin()
	h.do(c, "POST", "/admin/groups", url.Values{"name": {"Família Souza"}})
	g := h.reload("Família Souza")
	base := "/admin/groups/" + strconv.FormatInt(g.ID, 10)
	h.do(c, "POST", base+"/guests", url.Values{"name": {"Zé"}})
	g = h.reload("Família Souza")
	person := "/admin/guests/" + strconv.FormatInt(g.Guests[0].ID, 10)
	if _, body := h.do(c, "POST", person+"/delete", nil); !strings.Contains(body, "Zé saiu da lista") {
		t.Error("undo bar missing")
	}
	h.do(c, "POST", person+"/restore", nil)
	h.do(c, "POST", person+"/answer", url.Values{"answer": {"yes"}})
	if _, body := h.do(c, "GET", "/admin/buffet", nil); !strings.Contains(body, "1. Zé") || !strings.Contains(body, "Todo mundo já respondeu.") {
		t.Error("buffet list")
	}
	_, body := h.do(c, "POST", "/admin/settings", url.Values{"bride": {"Helena"}, "groom": {"Rafael"}, "date": {"2027-08-13"}, "time": {"23:30"}, "deadline": {"garbage"}, "city": {"Petrolina, PE"}, "ceremony": {"Igreja Matriz"}})
	h.do(c, "POST", "/admin/settings", url.Values{"bride": {"Helena"}, "groom": {"Rafael"}, "date": {"2027-08-13"}, "time": {"23:30"}, "ceremony": {"Igreja Matriz"}, "city": {" "}}) // an empty city is ignored
	if !strings.Contains(body, "às 01h30") || !strings.Contains(body, "Helena e Rafael") {
		t.Error("settings page")
	}
	_, body = h.do(client(), "GET", "/i/"+g.Token, nil)
	for _, want := range []string{"Às 23h30", "sexta-feira, 13 de agosto", "15 de julho de 2027", "Faltam 14 dias", ">Petrolina, PE<", "Petrolina é muito quente", "q=Igreja&#43;Matriz%2C&#43;Petrolina%2C&#43;PE"} {
		if !strings.Contains(body, want) {
			t.Errorf("invitation is missing %q", want)
		}
	}
}

func TestPurgeRespectsUndoWindow(t *testing.T) {
	h := start(t, nil)
	ctx := context.Background()
	g := h.family("A", "Ana")
	h.app.store.DeleteGroup(ctx, g.ID)
	h.app.store.Purge(ctx)
	if err := h.app.store.RestoreGroup(ctx, g.ID); err != nil {
		t.Fatal("purged too early:", err)
	}
	h.app.store.db.Exec(`UPDATE groups SET deleted_at = 1`)
	h.app.store.Purge(ctx)
	if err := h.app.store.RestoreGroup(ctx, g.ID); err != errNotFound {
		t.Error("old entry not purged")
	}
}

func TestClean(t *testing.T) {
	if got := clean("  a\u202e\x00b\n\tc\xff ", 10); got != "ab c" {
		t.Errorf("%q", got)
	}
	if got := clean("ção longo", 4); got != "ção" {
		t.Errorf("%q", got)
	}
}

func TestTurnstileConfig(t *testing.T) {
	t.Setenv("TURNSTILE_SITE_KEY", "key")
	if c, err := loadConfig(); err != nil || c.TurnstileKey != "" {
		t.Errorf("site key without secret must turn Turnstile off: %q, %v", c.TurnstileKey, err)
	}
	t.Setenv("TURNSTILE_SECRET_KEY", "sec")
	if c, err := loadConfig(); err != nil || c.TurnstileKey != "key" {
		t.Errorf("both keys: %q, %v", c.TurnstileKey, err)
	}
	t.Setenv("TURNSTILE_SITE_KEY", "")
	if _, err := loadConfig(); err == nil {
		t.Error("secret without site key must be refused")
	}
}

func TestReceptionTime(t *testing.T) {
	h := start(t, nil)
	c, g := h.admin(), h.family("A", "Ana")
	for _, x := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"time": {"16:00"}}, "Às 18h00"},
		{url.Values{"time": {"16:00"}, "reception_time": {"19:30"}}, "Às 19h30"},
		{url.Values{"time": {"17:00"}}, "Às 19h30"},
		{url.Values{"time": {"17:00"}, "reception_time": {"garbage"}}, "Às 19h30"},
		{url.Values{"time": {"17:00"}, "reception_time": {""}}, "Às 19h00"},
	} {
		h.do(c, "POST", "/admin/settings", x.form)
		if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, x.want) {
			t.Errorf("%v: invitation is missing %q", x.form, x.want)
		}
	}
}

func TestOldDatabaseUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE settings (id INTEGER PRIMARY KEY, bride TEXT NOT NULL DEFAULT '', groom TEXT NOT NULL DEFAULT '', date TEXT NOT NULL DEFAULT '',
		time TEXT NOT NULL DEFAULT '', ceremony TEXT NOT NULL DEFAULT '', reception TEXT NOT NULL DEFAULT '', deadline TEXT NOT NULL DEFAULT '2027-07-15');
		INSERT INTO settings (id, bride, ceremony) VALUES (1, 'Helena', 'Capela');
		CREATE TABLE groups (id INTEGER PRIMARY KEY AUTOINCREMENT, token TEXT NOT NULL UNIQUE, name TEXT NOT NULL, deleted_at INTEGER);
		CREATE TABLE guests (id INTEGER PRIMARY KEY AUTOINCREMENT, group_id INTEGER NOT NULL, name TEXT NOT NULL, answer TEXT NOT NULL DEFAULT '', diet TEXT NOT NULL DEFAULT '', deleted_at INTEGER);
		INSERT INTO groups (token, name) VALUES ('family', 'A'); INSERT INTO guests (group_id, name, answer) VALUES (1, 'Ana', 'yes'), (1, 'Bia', '')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	token := ""
	for range 2 { // the upgrade must also be safe on the next start
		st, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		g, err := st.GroupByToken(context.Background(), "family")
		if err != nil || len(g.Guests) != 2 || g.Guests[0].Answer != "yes" || len(g.Guests[0].Token) != 43 || g.Guests[0].Token == g.Guests[1].Token || token != "" && token != g.Guests[0].Token {
			t.Fatalf("guests after upgrade: %+v, %v", g, err)
		}
		token = g.Guests[0].Token
		c, err := st.Settings(context.Background())
		st.Close()
		if err != nil || c.Bride != "Helena" || c.Ceremony != "Capela" || c.City != "Juazeiro" || c.ReceptionTime != "" {
			t.Fatalf("settings after upgrade: %+v, %v", c, err)
		}
	}
}

func TestSplitPlace(t *testing.T) {
	for in, want := range map[string][2]string{
		"Capela das Flores":                      {"Capela das Flores", ""},
		"Capela das Flores - Rua A, 10 - Centro": {"Capela das Flores", "Rua A, 10 - Centro"},
		"Recanto Bem-te-vi":                      {"Recanto Bem-te-vi", ""},
	} {
		if name, address := splitPlace(in); name != want[0] || address != want[1] {
			t.Errorf("splitPlace(%q) = %q, %q", in, name, address)
		}
	}
}

func TestRenameGroupKeepsLinkAndAnswers(t *testing.T) {
	h := start(t, nil)
	c, g := h.admin(), h.family("Familia Sousa", "Ana")
	if err := h.app.store.SetAnswer(context.Background(), g.Guests[0].ID, "yes"); err != nil {
		t.Fatal(err)
	}
	path := "/admin/groups/" + strconv.FormatInt(g.ID, 10) + "/name"
	h.do(client(), "POST", path, url.Values{"name": {"Intruso"}}) // not logged in
	h.do(c, "POST", path, url.Values{"name": {"  Família   Souza "}})
	h.do(c, "POST", path, url.Values{"name": {" "}})
	after := h.reload("Família Souza")
	if after.ID != g.ID || after.Token != g.Token || len(after.Guests) != 1 || after.Guests[0].Answer != "yes" {
		t.Errorf("after rename: %+v", after)
	}
}

func (h *harness) upload(c *http.Client, path, name, content string) (int, string) {
	h.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	f, _ := m.CreateFormFile("file", name)
	io.WriteString(f, content)
	m.Close()
	res, err := c.Post(h.url+path, m.FormDataContentType(), &body)
	if err != nil {
		h.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestMusic(t *testing.T) {
	h := start(t, nil)
	g, song := h.family("A", "Ana"), "ID3"+strings.Repeat("la", 100_000)
	files := func() int { list, _ := os.ReadDir(h.app.cfg.DataDir); return len(list) }
	current := func() settings { c, _ := h.app.store.Settings(context.Background()); return c }

	h.upload(client(), "/admin/music", "x.mp3", song)
	if current().MusicFile != "" || files() != 0 {
		t.Fatal("a visitor could upload")
	}
	c := h.admin()
	if _, body := h.upload(c, "/admin/music", "x.mp3", "<script>alert(1)</script>"); !strings.Contains(body, "não é MP3") {
		t.Error("a file that is not audio was not refused")
	}
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); strings.Contains(body, "<audio") {
		t.Error("player shown without music")
	}
	h.upload(c, "/admin/music", "../../Nossa música.mp3", song)
	first := current()
	if first.Music != "Nossa música.mp3" || files() != 1 {
		t.Fatalf("after upload: %+v, %d files", first, files())
	}
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, `src="/music/`+first.MusicFile) {
		t.Error("the invitation does not have the music")
	}
	if status, part := h.do(client(), "GET", "/music/"+first.MusicFile, nil, "Range", "bytes=0-1"); status != http.StatusPartialContent || part != "ID" {
		t.Errorf("range request: %d %q", status, part)
	}
	for _, p := range []string{"/music/test.db", "/music/..%2Fwedding.db"} {
		if status, _ := h.do(client(), "GET", p, nil); status != 404 {
			t.Errorf("%s: %d", p, status)
		}
	}
	h.do(c, "POST", "/admin/settings", url.Values{"bride": {"Ana"}})
	if current().MusicFile != first.MusicFile {
		t.Error("saving the settings lost the music")
	}
	if first.MusicStart != 0 || !first.MusicLoop {
		t.Errorf("default options: %+v", first)
	}
	h.do(client(), "POST", "/admin/music/options", url.Values{"minutes": {"9"}}) // not logged in
	h.do(c, "POST", "/admin/music/options", url.Values{"minutes": {"1"}, "seconds": {"5"}})
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, first.MusicFile+`#t=65" data-start="65" preload="none"></audio>`) {
		t.Error("the invitation does not follow the starting point")
	}
	h.do(c, "POST", "/admin/music/options", url.Values{"minutes": {"-3"}, "seconds": {"900"}, "loop": {"1"}})
	if x := current(); x.MusicStart != 59 || !x.MusicLoop {
		t.Errorf("options out of range: %+v", x)
	}
	h.upload(c, "/admin/music", "outra.m4a", "\x00\x00\x00\x20ftypM4A rest")
	if x := current(); !strings.HasSuffix(x.MusicFile, ".m4a") || x.MusicStart != 0 || files() != 1 {
		t.Errorf("after replacing: %+v, %d files", x, files())
	}
	h.do(client(), "POST", "/admin/music/delete", nil)
	if current().MusicFile == "" {
		t.Error("a visitor could remove the music")
	}
	h.do(c, "POST", "/admin/music/delete", nil)
	if current().MusicFile != "" || files() != 0 {
		t.Error("the music was not removed")
	}
}

func TestPersonalLink(t *testing.T) {
	h := start(t, nil)
	c, g := h.admin(), h.family("Familia Sousa", "Ana", "Bia")
	ana, bia := g.Guests[0], g.Guests[1]
	path := "/admin/guests/" + strconv.FormatInt(ana.ID, 10) + "/message"
	h.do(client(), "POST", path, url.Values{"message": {"Intruso"}}) // not logged in
	if h.reload(g.Name).Guests[0].Message != "" {
		t.Fatal("a visitor could write a message")
	}
	h.do(c, "POST", path, url.Values{"message": {" Você é <b>especial</b> \r\n\r\n  Rute 1:16 "}})

	_, own := h.do(client(), "GET", "/i/"+ana.Token, nil)
	if !strings.Contains(own, "Para Ana") || !strings.Contains(own, "Você é &lt;b&gt;especial&lt;/b&gt;\nRute 1:16") || strings.Contains(own, "Bia") || strings.Contains(own, "Familia Sousa") {
		t.Error("wrong content on the guest's own link")
	}
	if _, body := h.do(client(), "GET", "/i/"+bia.Token, nil); !strings.Contains(body, "Para Bia") || strings.Contains(body, `id="recado"`) || strings.Contains(body, "Ana") {
		t.Error("wrong content for a guest without a message")
	}
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, "Ana") || !strings.Contains(body, "Bia") || strings.Contains(body, "especial") || strings.Contains(body, "Para Ana") {
		t.Error("wrong content on the family link")
	}

	h.do(client(), "POST", "/i/"+ana.Token, url.Values{key("answer", ana.ID): {"yes"}, key("answer", bia.ID): {"no"}})
	if x := h.reload(g.Name).Guests; x[0].Answer != "yes" || x[1].Answer != "" {
		t.Errorf("after the guest's answer: %+v", x)
	}
	h.app.store.DeleteGuest(context.Background(), ana.ID)
	h.app.store.DeleteGroup(context.Background(), g.ID)
	for _, token := range []string{ana.Token, bia.Token} {
		if status, _ := h.do(client(), "GET", "/i/"+token, nil); status != 404 {
			t.Errorf("removed guest's link: %d", status)
		}
	}
}

func TestMessageLimits(t *testing.T) {
	if got := cleanLines(strings.Repeat("é", 400), maxMessage, 6); len([]rune(got)) != maxMessage {
		t.Errorf("%d characters", len([]rune(got)))
	}
	if got := cleanLines("1\n2\n3\n4", 300, 3); got != "1\n2\n3 4" {
		t.Errorf("%q", got)
	}
}

func TestPhoto(t *testing.T) {
	h := start(t, nil)
	c, g := h.admin(), h.family("A", "Ana")
	picture := func(width, height int) string {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
			t.Fatal(err)
		}
		// An EXIF block right after the start marker, as cameras write it.
		return b.String()[:2] + "\xFF\xE1\x00\x10Exif\x00\x00SECRETGP" + b.String()[2:]
	}
	current := func() settings { c, _ := h.app.store.Settings(context.Background()); return c }
	h.upload(client(), "/admin/photo", "x.jpg", picture(30, 40))
	for _, bad := range []string{"not a picture", picture(maxPhotoSide+1, 10)} {
		if _, body := h.upload(c, "/admin/photo", "x.jpg", bad); !strings.Contains(body, "Não conseguimos usar essa foto") {
			t.Error("a bad photo was accepted")
		}
	}
	if current().Photo != "" {
		t.Fatal("a photo was saved without login or validation")
	}
	h.upload(c, "/admin/photo", "x.jpg", picture(30, 40))
	first := current()
	status, body := h.do(client(), "GET", "/photo/"+first.Photo, nil)
	if status != 200 || !strings.HasPrefix(body, "RIFF") || !strings.HasPrefix(body[8:], "WEBP") || strings.Contains(body, "SECRET") {
		t.Errorf("photo: %d, %d bytes", status, len(body))
	}
	h.do(c, "POST", "/admin/photo/focus", url.Values{"focus": {"30"}})
	h.do(c, "POST", "/admin/photo/focus", url.Values{"focus": {"30;x"}})
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, first.Photo) || !strings.Contains(body, "object-position: 30% 30%") {
		t.Error("the invitation does not show the photo")
	}
	h.do(c, "POST", "/admin/photo/delete", nil)
	if list, _ := os.ReadDir(h.app.cfg.DataDir); current().Photo != "" || len(list) != 0 {
		t.Error("the photo was not removed")
	}
}

func TestVerses(t *testing.T) {
	h := start(t, nil)
	c, g := h.admin(), h.family("A", "Ana")
	list := func() []verse { v, _ := h.app.store.Verses(context.Background()); return v }
	h.do(client(), "POST", "/admin/verses", url.Values{"text": {"Intruso"}})
	h.do(c, "POST", "/admin/verses", url.Values{"text": {"  "}})
	if len(list()) != 0 {
		t.Fatal("a verse was saved without login or text")
	}
	for i := range maxVerses + 2 {
		h.do(c, "POST", "/admin/verses", url.Values{"ref": {"Rute 2:16"}, "text": {"“Verso " + strconv.Itoa(i) + "”"}, "align": {"left"}})
	}
	if v := list(); len(v) != maxVerses || v[0].Text != "Verso 0" || v[0].Align != "left" {
		t.Fatalf("%+v", v)
	}
	path := "/admin/verses/" + strconv.FormatInt(list()[0].ID, 10)
	h.do(c, "POST", path, url.Values{"ref": {"Colossenses 3:14"}, "text": {"<b>Amor</b>"}, "align": {"evil"}})
	if _, body := h.do(client(), "GET", "/i/"+g.Token, nil); !strings.Contains(body, `<blockquote class="verse center"><p>“&lt;b&gt;Amor&lt;/b&gt;”</p><cite>Colossenses 3:14</cite>`) || strings.Count(body, "<blockquote") != maxVerses {
		t.Error("wrong verses on the invitation")
	}
	h.do(c, "POST", path+"/delete", nil)
	if len(list()) != maxVerses-1 {
		t.Error("the verse was not removed")
	}
}

func TestDeadlineReminder(t *testing.T) {
	h := start(t, nil)
	g := h.family("A", "Ana")
	page := func() string { _, body := h.do(client(), "GET", "/i/"+g.Token, nil); return body }
	h.app.now = func() time.Time { return time.Date(2027, 6, 1, 12, 0, 0, 0, brazil) }
	if body := page(); !strings.Contains(body, ">Confirme sua presença até 15 de julho<") || strings.Contains(body, `class="soon"`) {
		t.Error("far from the deadline")
	}
	h.app.now = func() time.Time { return time.Date(2027, 7, 12, 12, 0, 0, 0, brazil) }
	if body := page(); !strings.Contains(body, `class="soon" href="#presenca">Faltam 3 dias para confirmar<`) {
		t.Error("near the deadline")
	}
	h.do(client(), "POST", "/i/"+g.Token, url.Values{key("answer", g.Guests[0].ID): {"no"}})
	if strings.Contains(page(), `id="reminder"`) {
		t.Error("reminder shown to who has answered")
	}
}
