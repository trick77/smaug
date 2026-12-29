package alert

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

// A group stands for its members: their lines are its own, and what joins it is no news.
func TestGroup(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		bob, ann := fx.line("error", "login bob", long), fx.line("error", "login ann", long)
		fx.wait(time.Minute)
		fx.wantTitles("new", "Smaug: 2 new problems")
		g, err := fx.patterns.Group(t.Context(), bob, []int{1}, false)
		if err != nil {
			t.Fatal(err)
		}
		if id := fx.line("error", "login eve", long); id != g.ID {
			t.Fatalf("a line of the group got %s", id)
		}
		fx.wait(time.Minute)
		fx.wantTitles("grouped")

		last := time.Now().Add(day)
		fx.counts = []logdb.PatternCount{{ID: bob, Count: 3, Last: last}, {ID: ann, Count: 4, Last: last}, {ID: g.ID, Count: 1}}
		fx.wait(day)
		if len(fx.sent) != 1 || !strings.Contains(fx.sent[0].Body, "(8 lines") {
			t.Errorf("reminder = %+v, want the 8 lines of all three", fx.sent)
		}
		fx.wantTitles("a day later", "Smaug: 1 problem goes on")

		// Without the log store the group's own last line decides.
		fx.line("error", "login ann", long)
		if err := fx.patterns.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		fx.countErr = errors.New("log store down")
		fx.wait(day)
		fx.wantTitles("uncounted", "Smaug: 1 problem goes on")
		fx.countErr = nil

		fx.set(g.ID, store.StateIgnored)
		fx.line("error", "login joe", long)
		fx.wait(2 * day)
		fx.wantTitles("ignored")
	})
}
