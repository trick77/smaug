package alert

import (
	"cmp"
	"fmt"
	"net/url"
	"unicode/utf8"

	"github.com/trick77/toolkit/notify"

	"github.com/trick77/smaug/internal/store"
)

const (
	// maxListed is how many patterns or hosts a message names, the rest is a number.
	maxListed = 10
	// maxBody is a message's length in characters. A service refuses one that is too long, each time anew: Pushover takes
	// 1024 characters, the least of all toolkit knows.
	maxBody = 1000
	// maxApp and maxTemplate are in characters. A masked one takes up to three bytes.
	maxApp      = 60
	maxTemplate = 120
)

// finding is a pattern to be named in a message.
type finding struct {
	store.Pattern
	lines int64 // 0 = not known
}

func newMessage(found []finding, publicURL string) notify.Message {
	title := "Smaug: 1 new problem"
	if len(found) > 1 {
		title = fmt.Sprintf("Smaug: %d new problems", len(found))
	}
	return notify.Message{Title: title, Body: list("", found, publicURL), Severity: notify.High}
}

func returnedMessage(found []finding, publicURL string) notify.Message {
	title := "Smaug: 1 problem is back"
	if len(found) > 1 {
		title = fmt.Sprintf("Smaug: %d problems are back", len(found))
	}
	return notify.Message{Title: title, Body: list("You had marked this as done:\n\n", found, publicURL), Severity: notify.High}
}

func reminderMessage(found []finding, publicURL string) notify.Message {
	title := "Smaug: 1 problem goes on"
	if len(found) > 1 {
		title = fmt.Sprintf("Smaug: %d problems go on", len(found))
	}
	return notify.Message{Title: title, Body: list("In the last 24 hours, ignore a problem to stop this:\n\n", found, publicURL),
		Severity: notify.Normal}
}

// list names the patterns below intro. Never a line itself, and the template only defused: whoever can make an app log
// something decides what it says.
func list(intro string, found []finding, publicURL string) string {
	entries := make([]string, len(found))
	for i, f := range found {
		e := fmt.Sprintf("%s · %s · %s", notify.Plain(f.App, maxApp), cmp.Or(f.Level, "no level"),
			notify.Plain(f.Template, maxTemplate))
		switch {
		case f.lines == 1:
			e += " (1 line)"
		case f.lines > 1:
			e += fmt.Sprintf(" (%d lines)", f.lines)
		}
		if publicURL != "" {
			e += "\n" + problemURL(publicURL, f.ID)
		}
		entries[i] = e
	}
	all := ""
	if publicURL != "" {
		all = "\n" + publicURL + "/"
	}
	return fit(intro, entries, "\n\n", all)
}

// fit joins as many entries, at least one, as maxListed and maxBody allow. Of the rest it gives the number, all behind it.
func fit(intro string, entries []string, sep, all string) string {
	body, size := intro, utf8.RuneCountInString(intro)
	for i, e := range entries {
		if i > 0 {
			e = sep + e
		}
		rest := ""
		if left := len(entries) - i - 1; left > 0 {
			rest = fmt.Sprintf("%sand %d more%s", sep, left, all)
		}
		size += utf8.RuneCountInString(e)
		if i > 0 && (i == maxListed || size+utf8.RuneCountInString(rest) > maxBody) {
			return body + fmt.Sprintf("%sand %d more%s", sep, len(entries)-i, all)
		}
		body += e
	}
	return body
}

// problemURL is the Overview (ui/src/pages/Overview.tsx) at a problem, whatever its state by then.
func problemURL(publicURL, id string) string {
	return publicURL + "/?" + url.Values{"problem": {id}}.Encode()
}

func silentMessage(hosts []store.Host) notify.Message {
	title := "Smaug: host " + hosts[0].Name + " is silent"
	if len(hosts) > 1 {
		title = fmt.Sprintf("Smaug: %d hosts are silent", len(hosts))
	}
	lines := make([]string, len(hosts))
	for i, h := range hosts {
		lines[i] = h.Name + ": nothing heard from its agent since " + h.LastSeen.UTC().Format("2006-01-02 15:04 UTC")
	}
	return notify.Message{Title: title, Body: fit("", lines, "\n", ""), Severity: notify.High}
}

func backMessage(hosts []store.Host) notify.Message {
	title := "Smaug: host " + hosts[0].Name + " is back"
	if len(hosts) > 1 {
		title = fmt.Sprintf("Smaug: %d hosts are back", len(hosts))
	}
	lines := make([]string, len(hosts))
	for i, h := range hosts {
		lines[i] = h.Name + ": its agent reports again"
	}
	return notify.Message{Title: title, Body: fit("", lines, "\n", ""), Severity: notify.Normal}
}
