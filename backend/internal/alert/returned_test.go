package alert

import (
	"testing"
	"time"

	"github.com/trick77/toolkit/notify"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

const oneBack = "Smaug: 1 problem is back"

func TestReturned(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		id := fx.line("error", "a", long)
		fx.wait(time.Minute)
		fx.wantTitles("new", oneNew)
		fx.set(id, store.StateDone)
		fx.counts = []logdb.PatternCount{{ID: id, Count: 3, Last: time.Now().Add(9 * day)}}
		fx.wait(time.Hour)
		fx.line("error", "a", long)
		fx.wait(2 * day)
		fx.wantTitles("done, the last lines and two reminders later")

		fx.channels = down
		fx.line("error", "a", long)
		fx.line("error", "b", long)
		fx.wait(time.Minute)
		fx.restart()
		fx.channels = up
		fx.wait(time.Minute)
		if len(fx.sent) != 2 || fx.sent[1].Severity != notify.High || fx.sent[1].Body !=
			"You had marked this as done:\n\nflow · error · a (3 lines)\nhttps://logs.example.com/?problem="+id {
			t.Errorf("sent %+v", fx.sent)
		}
		fx.wantTitles("back", oneNew, oneBack)
		fx.line("error", "a", long)
		fx.wait(time.Hour)
		fx.wantTitles("said once")
		fx.set(id, store.StateDone)
		fx.wait(2 * time.Hour)
		fx.line("error", "a", long)
		fx.wait(time.Minute)
		fx.wantTitles("back a second time", oneBack)
	})
}

// Who calls a problem done hears of it again, also of one that was never announced.
func TestReturned_silent(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		id := fx.line("", "without a level, while learning", long)
		fx.set(id, store.StateDone)
		fx.wait(2 * time.Hour)
		fx.line("", "without a level, while learning", long)
		fx.wait(time.Minute)
		fx.wantTitles("back", oneBack)
	})
}

// Decided before the pass: no news, but a known one is in the daily reminder.
func TestDecidedAtOnce(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		known := fx.line("error", "known", long)
		fx.set(known, store.StateKnown)
		fx.set(fx.line("error", "done", long), store.StateDone)
		fx.wait(time.Hour)
		fx.wantTitles("decided before the pass")
		fx.counts = []logdb.PatternCount{{ID: known, Count: 3, Last: time.Now().Add(day)}}
		fx.wait(day)
		fx.wantTitles("a day later", "Smaug: 1 problem goes on")
	})
}
