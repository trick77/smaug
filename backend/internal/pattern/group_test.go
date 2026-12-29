package pattern

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/store"
)

func TestRule(t *testing.T) {
	const template = "login of user=bob, with smtp from <*>"
	for want, words := range map[string][]int{
		"login of <*> with smtp from <*>":    {2},
		"login of <*> with <*> from <*>":     {4, 2},
		"<*> of user=bob, with smtp <*> <*>": {0, 5},
	} {
		if got, err := Rule(template, words); err != nil || got != want {
			t.Errorf("Rule(%v) = %q, %v, want %q", words, got, err, want)
		}
	}
	for what, words := range map[string][]int{"none": nil, "below": {-1}, "beyond": {7}, "twice": {2, 2}, "masked": {6}} {
		if got, err := Rule(template, words); !errors.Is(err, ErrRule) || got != "" {
			t.Errorf("%s: Rule(%v) = %q, %v, want ErrRule", what, words, got, err)
		}
	}
}

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		a, b           string
		match, overlap bool // a matches b; they overlap, in either order
	}{
		{"a b", "a b", true, true},
		{"a <*>", "a b", true, true},
		{"a <*>", "a <*>", true, true},
		{"a <*>", "a x=<*>", true, true},
		{"a b", "a <*>", false, true},
		{"a <*>", "<*> b", false, true},
		{"a <*>", "b <*>", false, false},
		{"a <*>", "a b c", false, false},
		{"a <*>", "a", false, false},
		{"a x<*>", "a xy", false, false}, // only a whole word stands for any
	} {
		if got := Match(tc.a, tc.b); got != tc.match || Covers(tc.a, tc.b) != got {
			t.Errorf("Match(%q, %q) = %v", tc.a, tc.b, got)
		}
		if Overlap(tc.a, tc.b) != tc.overlap || Overlap(tc.b, tc.a) != tc.overlap {
			t.Errorf("Overlap(%q, %q) is not %v", tc.a, tc.b, tc.overlap)
		}
	}
}

// long is a message of 700 bytes whose template is cut.
func long(user string) string {
	msg := "login of " + user + " failed" + strings.Repeat(" on a relay it may not use, says é", 30)
	return msg[:700-len("end")] + "end"
}

func TestCut(t *testing.T) {
	// A cut before a space and before a rune of two bytes give the shortest template.
	for name, tc := range map[string]struct {
		msg string
		n   int
		cut bool
	}{
		"shorter":       {strings.Repeat("a", MaxTemplate-utf8.UTFMax-1), MaxTemplate - utf8.UTFMax - 1, false},
		"cut":           {strings.Repeat("a", MaxTemplate+9), MaxTemplate, true},
		"at a space":    {strings.Repeat("a", MaxTemplate-1) + " bc", MaxTemplate - 1, true},
		"inside a rune": {strings.Repeat("a", MaxTemplate-3) + "😀", MaxTemplate - 3, true},
		"both":          {strings.Repeat("a", MaxTemplate-4) + " 😀", MaxTemplate - 4, true},
	} {
		if got := Mask(tc.msg); len(got) != tc.n || Cut(got) != tc.cut {
			t.Errorf("%s: %d bytes, cut %v, want %d, %v", name, len(got), Cut(got), tc.n, tc.cut)
		}
	}
	if got := wordsOf(Mask("a " + AnyRest)); slices.Contains(got, AnyRest) {
		t.Errorf("a message has the marker as a word: %q", got)
	}
}

// The cut moves with the length of the varying word, over the end of a word as well.
func TestRule_cut(t *testing.T) {
	bob := Mask(long("bob"))
	last := len(wordsOf(bob)) - 1
	rule, err := Rule(bob, []int{2})
	if err != nil || !strings.HasPrefix(rule, "login of <*> failed on a ") || !strings.HasSuffix(rule, " "+AnyRest) ||
		len(wordsOf(rule)) != last+1 || !Cut(rule) {
		t.Fatalf("rule = %q, %v", rule, err)
	}
	for _, template := range []string{bob, rule} {
		if _, err := Rule(template, []int{last}); !errors.Is(err, ErrRule) || !strings.Contains(err.Error(), "cut off") {
			t.Errorf("the word at the cut = %v, want ErrRule", err)
		}
	}
	wide, err := Rule(rule, []int{3})
	if err != nil || !Covers(wide, rule) || Covers(rule, wide) || !strings.HasSuffix(wide, " "+AnyRest) {
		t.Errorf("wider rule = %q, %v", wide, err)
	}
	for _, user := range []string{"a", "bob", "alexandra", "é", strings.Repeat("x", 40), strings.Repeat("x", 700)} {
		other := Mask(long(user + "x"))
		if len(other) < MaxTemplate-utf8.UTFMax || other == bob {
			t.Fatalf("%s: template = %q", user, other)
		}
		if !Match(rule, other) {
			t.Errorf("%s: %q does not match", user, other)
		}
		if from, err := Rule(other, []int{1}); len(wordsOf(other)) > 3 && (err != nil || Match(from, bob)) {
			t.Errorf("%s: a rule for another word matches: %q, %v", user, from, err)
		}
	}
	for n := range 60 { // each place of the cut
		other := Mask(long(strings.Repeat("x", n+1)))
		if back, err := Rule(other, []int{2}); err != nil || !Match(rule, other) || !Match(back, bob) {
			t.Errorf("a user of %d bytes: %v, %v, %v", n+1, err, Match(rule, other), Match(back, bob))
		}
	}
	if Match(rule, Mask(strings.Replace(long("bob"), "failed", "worked", 1))) || Match(rule, Mask(strings.Repeat("b", 700))) {
		t.Error("the rule matches another long message")
	}
}

func TestMatch_open(t *testing.T) {
	const rest = " " + AnyRest
	for _, tc := range []struct {
		a, b            string
		covers, overlap bool // a covers b; they overlap, in either order
	}{
		{"a <*>" + rest, "a b", true, true},
		{"a <*>" + rest, "a b c d", true, true},
		{"a <*>" + rest, "a", false, false},
		{"a <*>" + rest, "b c d", false, false},
		{"a <*>" + rest, "a <*>" + rest, true, true},
		{"a <*>" + rest, "a b c" + rest, true, true},
		{"a <*>" + rest, "a" + rest, false, true},
		{"a b" + rest, "a <*>" + rest, false, true},
		{"a b" + rest, "a <*> c", false, true},
		{"a b" + rest, "a c" + rest, false, false},
		{"a <*>", "a b" + rest, false, true},
		{"a <*>", "a" + rest, false, true},
		{"a <*>", "a b c" + rest, false, false},
	} {
		if got := Covers(tc.a, tc.b); got != tc.covers {
			t.Errorf("Covers(%q, %q) = %v", tc.a, tc.b, got)
		}
		if !strings.HasSuffix(tc.b, rest) && Match(tc.a, tc.b) != tc.covers {
			t.Errorf("Match(%q, %q) is not %v", tc.a, tc.b, tc.covers)
		}
		if Overlap(tc.a, tc.b) != tc.overlap || Overlap(tc.b, tc.a) != tc.overlap {
			t.Errorf("Overlap(%q, %q) is not %v", tc.a, tc.b, tc.overlap)
		}
	}
}

func TestRegistry_groupCut(t *testing.T) {
	fx := newRegistryFixture(t)
	of := func(msg string) Candidate { return Candidate{App: "mailcow", Level: "warn", Template: Mask(msg)} }
	bob, ann := of(long("bob")), of(long("alexandra"))
	// Its template ends before the messages differ: it matches both rules.
	huge := of("login of " + strings.Repeat("x", 600))
	fx.assign(bob, ann, huge)
	failed := fx.group(bob.id(), 3, 2)
	worked := func(user string) Candidate { return of(strings.Replace(long(user), "failed", "worked", 1)) }
	fx.assign(worked("bob"), worked("alexandra"))
	other := fx.group(worked("bob").id(), 2, 2)
	want := min(failed.ID, other.ID)
	for _, when := range []string{"grouped", "after a restart"} {
		fx.wantID(when, of(long("eve")), failed.ID)
		fx.wantID(when, worked("eve"), other.ID)
		fx.wantID(when+", ambiguous", huge, want)
		if p := fx.rows()[huge.id()]; p.MergedInto != failed.ID {
			t.Errorf("%s: the ambiguous one = %+v, want it in the first group", when, p)
		}
		fx.load()
	}
}

func login(user, service string) Candidate {
	return Candidate{App: "mailcow", Level: "warn", Template: "login of " + user + " with " + service + " from <*>"}
}

// group groups and checks how many members that makes.
func (fx *registryFixture) group(id string, members int, words ...int) GroupResult {
	fx.t.Helper()
	dry, err := fx.reg.Group(fx.t.Context(), id, words, true)
	if err != nil {
		fx.t.Fatalf("dry run: %v", err)
	}
	got, err := fx.reg.Group(fx.t.Context(), id, words, false)
	if err != nil || got != dry || got.Members != members {
		fx.t.Fatalf("Group = %+v, %v, the dry run %+v, want %d members", got, err, dry, members)
	}
	fx.wantConsistent()
	return got
}

func (fx *registryFixture) wantID(what string, c Candidate, want string) {
	fx.t.Helper()
	if got := fx.assign(c)[0]; got != want {
		fx.t.Errorf("%s: id = %s, want %s", what, got, want)
	}
}

func TestRegistry_group(t *testing.T) {
	fx := newRegistryFixture(t)
	bob, ann := login("bob", "smtp"), login("ann", "imap")
	other := login("bob", "smtp")
	other.Level = "error"
	fx.assign(bob)
	fx.now = fx.now.Add(time.Hour)
	fx.assign(ann, other)
	if err := fx.reg.SetState(t.Context(), ann.id(), store.StateKnown); err != nil {
		t.Fatal(err)
	}

	rows := len(fx.rows())
	if _, err := fx.reg.Group(t.Context(), ann.id(), []int{2, 4}, true); err != nil || len(fx.rows()) != rows {
		t.Errorf("dry run: %v, %d rows, want %d", err, len(fx.rows()), rows)
	}
	fx.wantID("after a dry run", bob, bob.id())

	g := fx.group(ann.id(), 2, 2, 4)
	if want := (GroupResult{ID: login("<*>", "<*>").id(), Template: login("<*>", "<*>").Template, Members: 2,
		State: store.StateKnown}); g != want {
		t.Errorf("group = %+v, want %+v", g, want)
	}
	if p := fx.rows()[g.ID]; !p.FirstSeen.Equal(fx.now.Add(-time.Hour)) || !p.Silent {
		t.Errorf("row = %+v, want it silent and as old as its oldest member", p)
	}
	adds := fx.st.adds
	for _, when := range []string{"grouped", "after a restart"} {
		fx.wantID(when, login("eve", "sieve"), g.ID)
		fx.wantID(when, bob, g.ID)
		fx.wantID(when+", level", other, other.id())
		if fx.st.adds != adds {
			t.Errorf("%s: a line of the group was a new pattern", when)
		}
		fx.load()
	}
	longer, differs := login("eve you", "smtp"), Candidate{App: "mailcow", Level: "warn", Template: "logout of eve with smtp from <*>"}
	raw := bob
	raw.Raw = true
	for what, c := range map[string]Candidate{"a word more": longer, "another word": differs, "raw": raw} {
		fx.wantID(what, c, c.id())
	}
	if _, err := fx.reg.Group(t.Context(), bob.id(), []int{2}, true); !errors.Is(err, store.ErrNoPattern) {
		t.Errorf("a group from a member = %v", err)
	}

	if err := fx.reg.Ungroup(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := fx.rows()[g.ID]; ok {
		t.Error("the row the grouping made is still there")
	}
	fx.wantConsistent()
	for _, when := range []string{"ungrouped", "after a restart"} {
		if now := fx.rows(); now[ann.id()].State() != store.StateKnown || now[bob.id()].State() != store.StateNew {
			t.Errorf("%s: %+v, want the members as before", when, now)
		}
		fx.wantID(when, bob, bob.id())
		fx.wantID(when, login("eve", "sieve"), login("eve", "sieve").id())
		fx.load()
	}
	fx.wantConsistent()
	if err := fx.reg.Ungroup(t.Context(), g.ID); !errors.Is(err, store.ErrNoGroup) {
		t.Errorf("Ungroup twice = %v", err)
	}
}

func TestRegistry_groupsOverlap(t *testing.T) {
	fx := newRegistryFixture(t)
	bob, ann, imap := login("bob", "smtp"), login("ann", "smtp"), login("bob", "imap")
	fx.assign(bob, ann, imap)
	users := fx.group(bob.id(), 2, 2)
	for _, dryRun := range []bool{true, false} {
		_, err := fx.reg.Group(t.Context(), imap.id(), []int{4}, dryRun)
		if !errors.Is(err, ErrGroupOverlap) || !strings.Contains(err.Error(), users.Template) {
			t.Errorf("partial overlap, dry run %v = %v, want it refused with the other's template", dryRun, err)
		}
	}
	// From another problem, wide enough for all of the first group: bob, ann, imap and the group itself.
	all := fx.group(imap.id(), 4, 2, 4)
	for range 2 { // the second time after a restart
		if len(fx.reg.rules) != 1 || len(fx.reg.rules[kind{"mailcow", "warn", false}]) != 1 {
			t.Errorf("rules = %+v, want one", fx.reg.rules)
		}
		fx.wantID("absorbed", bob, all.ID)
		fx.load()
	}
	// Wider still, from the group.
	most := fx.group(all.ID, 5, 0)
	fx.wantID("widened", login("eve", "sieve"), most.ID)
	if p := fx.rows()[users.ID]; p.MergedInto != most.ID || p.GroupedAt != nil {
		t.Errorf("the first group = %+v, want it a member of the last", p)
	}

	// At its end only what was logged is left.
	if err := fx.reg.Ungroup(t.Context(), most.ID); err != nil {
		t.Fatal(err)
	}
	if rows := fx.rows(); len(rows) != 3 || len(fx.reg.rules) != 0 {
		t.Errorf("left: %+v, %+v", rows, fx.reg.rules)
	}
	fx.wantConsistent()
	masked := login("<*>", "smtp") // now a message like any other
	fx.wantID("a deleted id", masked, users.ID)
	if p := fx.rows()[users.ID]; p.GroupMade || p.State() != store.StateNew {
		t.Errorf("row = %+v, want a new problem", p)
	}
	fx.wantConsistent()
}

func TestRegistry_groupErrors(t *testing.T) {
	fx := newRegistryFixture(t)
	fx.assign(cands("flow", MaxPerApp+1)...)
	for what, tc := range map[string]struct {
		id    string
		words []int
		want  error
	}{
		"unknown":  {"unknown", []int{0}, store.ErrNoPattern},
		"overflow": {Overflow("flow"), []int{0}, ErrRule},
		"no word":  {cand("flow", 0).id(), nil, ErrRule},
	} {
		if _, err := fx.reg.Group(t.Context(), tc.id, tc.words, false); !errors.Is(err, tc.want) {
			t.Errorf("%s = %v, want %v", what, err, tc.want)
		}
	}
	// The overflow pattern is no member of anything, however wide the rule.
	n := len(strings.Split(OverflowTemplate, " "))
	c := Candidate{App: "pg", Template: strings.TrimSpace(strings.Repeat("w ", n))}
	fx.assign(c)
	if err := fx.st.AddPatterns(t.Context(), []store.Pattern{{ID: Overflow("pg"), App: "pg", Template: OverflowTemplate}}); err != nil {
		t.Fatal(err)
	}
	fx.load()
	words := make([]int, n)
	for i := range words {
		words[i] = i
	}
	fx.group(c.id(), 1, words...)
}

// A message whose words are masked by themselves has the rule for its template: it becomes the group.
func TestRegistry_groupExisting(t *testing.T) {
	fx := newRegistryFixture(t)
	masked, bob := login("<*>", "smtp"), login("bob", "smtp")
	fx.assign(masked, bob)
	if err := fx.reg.SetState(t.Context(), masked.id(), store.StateDone); err != nil {
		t.Fatal(err)
	}
	if g := fx.group(bob.id(), 1, 2); g.ID != masked.id() || g.State != store.StateDone {
		t.Errorf("group = %+v, want the done one", g)
	}
	// A line of a member's kind brings the done group back.
	fx.now = fx.now.Add(2 * returnGrace)
	bob.Time = fx.now
	fx.wantID("back", bob, masked.id())
	if p := fx.rows()[masked.id()]; p.State() != store.StateNew || p.ReturnedAt == nil {
		t.Errorf("row = %+v, want it back", p)
	}
}

// A new group takes the state over in memory too, and a member's own waits for the group's end.
func TestRegistry_groupDone(t *testing.T) {
	fx := newRegistryFixture(t)
	bob := login("bob", "smtp")
	fx.assign(bob)
	if err := fx.reg.SetState(t.Context(), bob.id(), store.StateDone); err != nil {
		t.Fatal(err)
	}
	g := fx.group(bob.id(), 1, 2)
	fx.now = fx.now.Add(2 * returnGrace)
	bob.Time = fx.now
	fx.assign(bob)
	if rows := fx.rows(); rows[g.ID].ReturnedAt == nil || rows[bob.id()].ReturnedAt != nil {
		t.Errorf("rows = %+v, want only the group back", rows)
	}
	if err := fx.reg.Ungroup(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	if fx.assign(bob); fx.rows()[bob.id()].ReturnedAt == nil {
		t.Error("the member did not come back after the group's end")
	}
}

func TestRegistry_pruneGroup(t *testing.T) {
	fx := newRegistryFixture(t)
	bob, ann := login("bob", "smtp"), login("ann", "smtp")
	fx.assign(bob, ann)
	g := fx.group(bob.id(), 2, 2)
	fx.now = fx.now.Add(2 * pruneGrace)
	fx.prune(1, ann.id()) // bob; the group has no line, but a member
	fx.wantID("a member left", bob, g.ID)
	fx.now = fx.now.Add(2 * pruneGrace)
	fx.prune(1, g.ID)
	fx.prune(1)
	if len(fx.reg.rules) != 0 || len(fx.rows()) != 0 {
		t.Errorf("left: %+v, %+v", fx.reg.rules, fx.rows())
	}
	fx.wantID("the rule went with the group", bob, bob.id())
	fx.wantConsistent()
}

// A group's last line is the latest of its members, also of one the rows do not have yet. So it is not pruned before them.
func TestRegistry_groupLastLine(t *testing.T) {
	fx := newRegistryFixture(t)
	start := fx.now
	masked, bob, ann := login("<*>", "smtp"), login("bob", "smtp"), login("ann", "smtp")
	fx.assign(masked.at(start), bob.at(start), ann.at(start))
	fx.now = start.Add(3 * time.Hour)
	bobs, anns := start.Add(2*time.Hour), start.Add(time.Hour)
	fx.assign(bob.at(bobs), ann.at(anns)) // not flushed
	existing := fx.group(bob.id(), 2, 2)
	fx.wantLastLine("an existing row", existing.ID, bobs)
	wide := fx.group(existing.ID, 3, 4)
	fx.wantLastLine("a new row", wide.ID, bobs)
	fx.flush()
	fx.wantLastLine("a member's own", ann.id(), anns)

	fx.now = fx.now.Add(2 * pruneGrace)
	if n, err := fx.reg.PruneBefore(t.Context(), bobs); err != nil || n != 1 || fx.rows()[wide.ID].GroupedAt == nil {
		t.Errorf("PruneBefore = %d, %v, rows %+v, want only ann gone", n, err, fx.rows())
	}
	last := bobs.Add(time.Hour)
	fx.assign(ann.at(last))
	fx.flush()
	fx.wantLastLine("a line of the group", wide.ID, last)
	fx.wantLastLine("its member", bob.id(), bobs)
	fx.wantConsistent()
}

func TestRegistry_groupLimit(t *testing.T) {
	fx := newRegistryFixture(t)
	for i := range store.MaxGroupsPerApp {
		c := Candidate{App: "flow", Level: "warn", Template: fmt.Sprintf("t%d x", i)}
		fx.assign(c)
		fx.group(c.id(), 1, 1)
	}
	c := Candidate{App: "flow", Level: "error", Template: "t x"}
	fx.assign(c)
	if _, err := fx.reg.Group(t.Context(), c.id(), []int{1}, false); !errors.Is(err, store.ErrTooManyGroups) {
		t.Errorf("one group too many = %v", err)
	}
	fx.wantID("refused", c, c.id())
	fx.wantConsistent()
}
