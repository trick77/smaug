package pattern

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// A rule is a template in which chosen words are Placeholder: each stands for exactly one word, whatever it is. Words
// are what single spaces separate, Mask leaves no others.
//
// A template cut at MaxTemplate ends somewhere in the message, and where depends on how long the varying words are. So a
// rule made from one is open: its last word is AnyRest instead of the fragment at the cut.

// AnyRest is the last word of an open rule: whatever follows, or nothing. Mask turns every kind of space into a plain
// one, so no message has a word with this no-break space in it.
const AnyRest = Placeholder + "\u00a0…"

// ErrRule is returned for words that make no rule out of a template.
var ErrRule = errors.New("cannot group")

// Cut reports whether the end of a template or a rule stands for more than it shows: its last word cannot be chosen.
func Cut(template string) bool {
	return full(template) || strings.HasSuffix(template, " "+AnyRest)
}

// full reports whether Mask may have cut the template. cut gives up to UTFMax-1 bytes so as not to end inside a rune,
// and a space before the cut is trimmed. A message that just fits counts as cut too: nothing tells them apart.
func full(template string) bool { return len(template) >= MaxTemplate-utf8.UTFMax }

// Rule replaces the words of a template at these indices by Placeholder, and the last word of a cut one by AnyRest.
func Rule(template string, words []int) (string, error) {
	if len(words) == 0 {
		return "", fmt.Errorf("%w: no word chosen", ErrRule)
	}
	split, open := wordsOf(template), Cut(template)
	chosen := make(map[int]bool, len(words))
	for _, i := range words {
		switch {
		case i < 0 || i >= len(split):
			return "", fmt.Errorf("%w: there is no word %d", ErrRule, i)
		case open && i == len(split)-1:
			return "", fmt.Errorf("%w: the message is cut off at word %d", ErrRule, i)
		case chosen[i]:
			return "", fmt.Errorf("%w: word %d is chosen twice", ErrRule, i)
		case split[i] == Placeholder:
			return "", fmt.Errorf("%w: word %d is a variable already", ErrRule, i)
		}
		chosen[i] = true
	}
	for i := range chosen {
		split[i] = Placeholder
	}
	if open {
		split[len(split)-1] = AnyRest
	}
	return strings.Join(split, " "), nil
}

// matcher is a rule taken apart.
type matcher struct {
	words []string // without AnyRest
	open  bool     // more words may follow
}

func matcherOf(rule string) matcher {
	words := wordsOf(rule)
	if last := len(words) - 1; words[last] == AnyRest {
		return matcher{words[:last], true}
	}
	return matcher{words, false}
}

// match reports whether the rule stands for the template of these words; cut says that the last one may be a fragment.
// An open rule also takes a cut template that ends before the rule's words do, as far as it goes: a longer varying word
// has pushed the rest out.
func (m matcher) match(words []string, cut bool) bool {
	if !m.open {
		return slices.EqualFunc(m.words, words, stands)
	}
	if len(words) < len(m.words) && !cut {
		return false
	}
	for i, w := range words[:min(len(words), len(m.words))] {
		fragment := cut && i == len(words)-1 && strings.HasPrefix(m.words[i], w)
		if !fragment && !stands(m.words[i], w) {
			return false
		}
	}
	return true
}

// stands reports whether a rule's word stands for w.
func stands(rule, w string) bool { return rule == w || rule == Placeholder }

// Match reports whether a template is one of those the rule stands for.
func Match(rule, template string) bool {
	return matcherOf(rule).match(wordsOf(template), full(template))
}

// Covers reports whether the rule wide matches everything that the rule narrow does.
func Covers(wide, narrow string) bool {
	w, n := matcherOf(wide), matcherOf(narrow)
	return (w.open || !n.open) && w.match(n.words, false)
}

// Overlap reports whether some template could match both rules. One cut before the rules differ does not count, else
// all long messages with the same beginning would exclude each other.
func Overlap(a, b string) bool {
	x, y := matcherOf(a), matcherOf(b)
	if len(x.words) > len(y.words) {
		x, y = y, x
	}
	return (x.open || len(x.words) == len(y.words)) &&
		slices.EqualFunc(x.words, y.words[:len(x.words)], func(a, b string) bool { return stands(a, b) || stands(b, a) })
}

func wordsOf(template string) []string { return strings.Split(template, " ") }
