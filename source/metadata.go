package source

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Deadline struct {
	At        *time.Time
	Date      *time.Time
	Precision string
}

var datePattern = regexp.MustCompile(`\d{2}\.\d{2}\.\d{4}|\d{4}-\d{2}-\d{2}`)
var clockPattern = regexp.MustCompile(`(?:\d{2}\.\d{2}\.\d{4}|\d{4}-\d{2}-\d{2})[ T]+([0-2][0-9]:[0-5][0-9](?::[0-5][0-9])?)`)
var offsetPattern = regexp.MustCompile(`(?i)(?:UTC|GMT|МСК)\s*([+-]\d{1,2})(?::([0-5][0-9]))?`)

func Stage(raw string) string {
	text := strings.ToLower(strings.ReplaceAll(raw, "ё", "е"))
	switch {
	case strings.Contains(text, "отмен"):
		return "pa"
	case strings.Contains(text, "заверш") || strings.Contains(text, "размещение окончено"):
		return "pc"
	case strings.Contains(text, "работа комиссии") || strings.Contains(text, "рассмотрени") || strings.Contains(text, "подведени") || strings.Contains(text, "оценка заявок"):
		return "ca"
	case strings.Contains(text, "подача заявок") || strings.Contains(text, "прием заявок") || strings.Contains(text, "прием предложений"):
		return "af"
	}
	return "unknown"
}
func Date(raw string) *time.Time {
	text := datePattern.FindString(raw)
	for _, layout := range []string{"02.01.2006", "2006-01-02"} {
		if t, err := time.Parse(layout, text); err == nil {
			return &t
		}
	}
	return nil
}
func ParseDeadline(raw, timezone string) Deadline {
	date := Date(raw)
	if date == nil {
		return Deadline{}
	}
	if at, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
		return Deadline{At: &at, Date: date, Precision: "time"}
	}
	clock := clockPattern.FindStringSubmatch(raw)
	if len(clock) == 0 {
		return Deadline{Date: date, Precision: "date"}
	}
	location := time.FixedZone("Europe/Moscow", 3*60*60)
	if named, err := time.LoadLocation(strings.TrimSpace(timezone)); timezone != "" && err == nil {
		location = named
	}
	offset := offsetPattern.FindStringSubmatch(raw + " " + timezone)
	if len(offset) > 0 {
		hours := 0
		minutes := 0
		fmt.Sscanf(offset[1], "%d", &hours)
		if len(offset) > 2 && offset[2] != "" {
			fmt.Sscanf(offset[2], "%d", &minutes)
		}
		if strings.HasPrefix(offset[1], "-") {
			minutes = -minutes
		}
		seconds := hours*3600 + minutes*60
		if strings.HasPrefix(strings.ToUpper(offset[0]), "МСК") {
			seconds += 3 * 3600
		}
		location = time.FixedZone("EIS", seconds)
	}
	layout := "2006-01-02 15:04"
	if len(clock[1]) > 5 {
		layout += ":05"
	}
	at, err := time.ParseInLocation(layout, date.Format("2006-01-02")+" "+clock[1], location)
	if err != nil {
		return Deadline{Date: date, Precision: "date"}
	}
	return Deadline{At: &at, Date: date, Precision: "time"}
}
