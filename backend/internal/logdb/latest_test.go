package logdb

import (
	"reflect"
	"testing"
	"time"
)

func TestPatternLatest(t *testing.T) {
	const good = `{"pattern":"b","latest":"{\"_time\":\"2026-12-24T10:00:01Z\",\"_msg\":\"say \\\"hi\\\"\"}","hosts":"[\"zen\",\"ark\"]"}` + "\n" +
		`{"pattern":"a","latest":"{\"_time\":\"2026-12-24T10:00:02Z\",\"_msg\":\"\"}","hosts":"[\"ark\"]"}` + "\n"
	c, got := answering(t, "/select/logsql/query", good)
	lines, err := c.PatternLatest(t.Context(), Filter{Start: from, End: to}, []string{"a", "", "b"})
	want := []PatternLine{{ID: "a", Time: from.Add(2 * time.Second), Hosts: []string{"ark"}},
		{ID: "b", Time: from.Add(time.Second), Msg: `say "hi"`, Hosts: []string{"ark", "zen"}}}
	if err != nil || !reflect.DeepEqual(lines, want) {
		t.Errorf("PatternLatest = %+v, %v, want %+v", lines, err, want)
	}
	args := statsArgs(`* "pattern":in("a","b") | stats by ("pattern") row_max(_time, _time, _msg) as latest, ` +
		`uniq_values("host") limit 20 as hosts`)
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}

	*got = nil
	if lines, err := c.PatternLatest(t.Context(), Filter{}, []string{""}); lines != nil || err != nil || *got != nil {
		t.Errorf("of no ids = %v, %v, asked %v", lines, err, *got)
	}
	for _, line := range []string{`{"pattern":"a","latest":"","hosts":"[]"}`, `{"pattern":"a","latest":"{}","hosts":"x"}`} {
		c, _ := answering(t, "/select/logsql/query", good+line)
		if lines, err := c.PatternLatest(t.Context(), Filter{Start: from, End: to}, []string{"a"}); lines != nil || err == nil {
			t.Errorf("%s = %v, %v, want an error", line, lines, err)
		}
	}
}
