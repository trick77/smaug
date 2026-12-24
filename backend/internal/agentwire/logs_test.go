package agentwire

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func pack(t *testing.T, r io.Reader) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.Copy(zw, r); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sample() Batch {
	ts := time.Date(2026, 12, 24, 10, 0, 0, 123456789, time.UTC)
	return Batch{Schema: LogsSchema, Containers: []ContainerLines{
		{ID: "c1", Name: "flow", Image: "flow:1", Runtime: "docker", Lines: []Line{
			{TS: ts, N: 0, Stream: StreamStdout, Text: `{"message":"a <b> & c"}`},
			{TS: ts, N: 1, Stream: StreamStderr, Text: "grüezi\twelt"},
			{TS: ts.Add(time.Nanosecond), N: 0, Stream: StreamStdout, Text: ""},
		}},
		{ID: "c2", Name: "netra", Image: "netra:1", Runtime: "podman", Lines: []Line{
			{TS: ts, N: 7, Stream: StreamStdout, Text: "x"},
		}},
	}}
}

func TestBatch_roundTrip(t *testing.T) {
	want := sample()
	body, err := EncodeBatch(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeBatch(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if got.Lines() != 4 {
		t.Errorf("Lines() = %d, want 4", got.Lines())
	}
	l := got.Containers[0].Lines[1]
	if p := l.Pos(); p.TS.Nanosecond() != 123456789 || p.N != 1 {
		t.Errorf("Pos() = %+v", p)
	}
}

func TestCursor_Less(t *testing.T) {
	ts := time.Date(2026, 12, 24, 10, 0, 0, 5, time.UTC)
	zoned := ts.In(time.FixedZone("CET", 3600))
	for name, tc := range map[string]struct {
		a, b Cursor
		want bool
	}{
		"equal":                   {Cursor{ts, 1}, Cursor{ts, 1}, false},
		"same ts, lower n":        {Cursor{ts, 0}, Cursor{ts, 1}, true},
		"same ts, higher n":       {Cursor{ts, 1}, Cursor{ts, 0}, false},
		"earlier ts, higher n":    {Cursor{ts, 9}, Cursor{ts.Add(1), 0}, true},
		"later ts, lower n":       {Cursor{ts.Add(1), 0}, Cursor{ts, 9}, false},
		"other zone, equal":       {Cursor{zoned, 1}, Cursor{ts, 1}, false},
		"other zone, lower n":     {Cursor{zoned, 0}, Cursor{ts, 1}, true},
		"other zone, earlier ts":  {Cursor{ts, 0}, Cursor{zoned.Add(1), 0}, true},
		"zero is below any other": {Cursor{}, Cursor{ts, 0}, true},
	} {
		if got := tc.a.Less(tc.b); got != tc.want {
			t.Errorf("%s: Less = %v, want %v", name, got, tc.want)
		}
	}
}

func TestStreamCursors(t *testing.T) {
	ts := time.Date(2026, 12, 24, 10, 0, 0, 5, time.UTC)
	low, high := Cursor{ts, 1}, Cursor{ts, 2}
	for name, tc := range map[string]struct {
		s      StreamCursors
		latest Cursor
		json   string
	}{
		"none":         {StreamCursors{}, Cursor{}, `{}`},
		"stdout only":  {StreamCursors{Stdout: low}, low, `{"stdout":{"ts":"2026-12-24T10:00:00.000000005Z","n":1}}`},
		"stderr only":  {StreamCursors{Stderr: low}, low, `{"stderr":{"ts":"2026-12-24T10:00:00.000000005Z","n":1}}`},
		"stdout ahead": {StreamCursors{Stdout: high, Stderr: low}, high, ""},
		"stderr ahead": {StreamCursors{Stdout: low, Stderr: high}, high,
			`{"stdout":{"ts":"2026-12-24T10:00:00.000000005Z","n":1},` +
				`"stderr":{"ts":"2026-12-24T10:00:00.000000005Z","n":2}}`},
	} {
		if got := tc.s.Latest(); got != tc.latest || got.IsZero() != (name == "none") {
			t.Errorf("%s: Latest = %+v, want %+v", name, got, tc.latest)
		}
		raw, err := json.Marshal(tc.s)
		if err != nil {
			t.Fatal(err)
		}
		if tc.json != "" && string(raw) != tc.json {
			t.Errorf("%s: JSON %s, want %s", name, raw, tc.json)
		}
		var back StreamCursors
		if err := json.Unmarshal(raw, &back); err != nil || back != tc.s {
			t.Errorf("%s: came back as %+v, %v", name, back, err)
		}
	}

	for stream, want := range map[string]StreamCursors{
		StreamStdout: {Stdout: high, Stderr: low}, StreamStderr: {Stdout: low, Stderr: high},
		"": {Stdout: high, Stderr: low}, "x": {Stdout: high, Stderr: low},
	} {
		s := StreamCursors{Stdout: low, Stderr: low}
		s.Set(stream, high)
		if s != want || s.Of(stream) != high {
			t.Errorf("Set(%q) = %+v, Of = %+v", stream, s, s.Of(stream))
		}
	}
}

func TestDecodeBatch_limit(t *testing.T) {
	const doc = `{"schema":1,"containers":[]}`
	padded := func(size int) []byte { return pack(t, strings.NewReader(doc+strings.Repeat(" ", size-len(doc)))) }
	if _, err := DecodeBatch(bytes.NewReader(padded(MaxLogsRaw))); err != nil {
		t.Errorf("exactly full: %v", err)
	}
	if _, err := DecodeBatch(bytes.NewReader(padded(MaxLogsRaw + 1))); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one byte over: %v, want ErrTooLarge", err)
	}
}

func TestDecodeBatch_refuses(t *testing.T) {
	body, err := EncodeBatch(sample())
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string][]byte{
		"empty":                 nil,
		"not gzip":              []byte(`{"schema":1}`),
		"not json":              pack(t, strings.NewReader("garbage")),
		"trailing json":         pack(t, strings.NewReader(`{"schema":1}{"schema":1}`)),
		"trailing bytes":        append(bytes.Clone(body), "garbage, longer than a header"...),
		"truncated":             body[:len(body)/2],
		"truncated in checksum": body[:len(body)-1],
	} {
		if _, err := DecodeBatch(bytes.NewReader(in)); err == nil || errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err = %v, want a decode error", name, err)
		}
	}
}

func TestContainer_omitsEmptyFields(t *testing.T) {
	got, err := json.Marshal(Container{Runtime: "docker", Name: "flow", Image: "flow:1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"runtime":"docker","name":"flow","image":"flow:1"}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
