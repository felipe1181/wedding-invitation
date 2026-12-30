package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The wedding is in UTC-3 and Brazil has no daylight saving time.
var brazil = time.FixedZone("BRT", -3*60*60)

var (
	months   = [...]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"}
	weekdays = [...]string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"}
)

func parseDate(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(time.DateOnly, s, brazil)
	return t, err == nil
}

func longDate(t time.Time) string {
	return fmt.Sprintf("%d de %s de %d", t.Day(), months[t.Month()-1], t.Year())
}

func shortDate(t time.Time) string {
	return fmt.Sprintf("%s, %d de %s", weekdays[t.Weekday()], t.Day(), months[t.Month()-1])
}

// clock formats "16:30" plus an hour offset as "18h30".
func clock(s string, plusHours int) (string, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return "", false
	}
	t = t.Add(time.Duration(plusHours) * time.Hour)
	return t.Format("15h04"), true
}

type deadline struct {
	Text      string
	Remaining string
	Closed    bool
	Soon      bool // 15 days or less to go
}

// deadlineAt describes the RSVP deadline; answers are accepted until the end of that day.
func deadlineAt(date string, now time.Time) deadline {
	day, ok := parseDate(date)
	if !ok {
		day, _ = parseDate("2027-07-15")
	}
	now = now.In(brazil)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, brazil)
	days := int(day.Sub(today).Hours() / 24)
	d := deadline{Text: longDate(day), Closed: days < 0, Soon: days >= 0 && days <= 15}
	switch {
	case d.Closed:
		d.Remaining = "Prazo encerrado"
	case days == 0:
		d.Remaining = "Hoje é o último dia"
	case days == 1:
		d.Remaining = "Falta 1 dia"
	default:
		d.Remaining = fmt.Sprintf("Faltam %d dias", days)
	}
	return d
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// clean normalises user text: valid UTF-8, single line, no control or invisible
// formatting characters, at most max runes.
func clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max]))
	}
	return s
}

// trimWeekday turns "sexta-feira" into "sexta".
func trimWeekday(s string) string { return strings.TrimSuffix(s, "-feira") }

// cityName drops the state: "Juazeiro, BA", "Juazeiro - BA" and "Juazeiro/BA" become "Juazeiro".
func cityName(city string) string {
	for _, sep := range []string{",", "/", " - ", " – ", "("} {
		city, _, _ = strings.Cut(city, sep)
	}
	return strings.TrimSpace(city)
}

// splitPlace separates "Capela das Flores - Rua A, 10" into the name and the address.
func splitPlace(place string) (name, address string) {
	name, address, _ = strings.Cut(strings.ReplaceAll(place, " – ", " - "), " - ")
	return strings.TrimSpace(name), strings.TrimSpace(address)
}

// maxMessage fits a short verse with its reference and still fills less than one screen.
const maxMessage = 300

// cleanLines is clean for a short text that may keep a few line breaks.
func cleanLines(s string, max, maxLines int) string {
	var lines []string
	for line := range strings.Lines(strings.ReplaceAll(s, "\r\n", "\n")) {
		if line = clean(line, max); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > maxLines {
		lines = append(lines[:maxLines-1], strings.Join(lines[maxLines-1:], " "))
	}
	out := []rune(strings.Join(lines, "\n"))
	return strings.TrimSpace(string(out[:min(len(out), max)]))
}
