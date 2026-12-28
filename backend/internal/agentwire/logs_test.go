package agentwire

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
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

// An agent and a hub of different versions understand each other: gzip and JSON are all there is to the format.
func TestBatch_plainFormat(t *testing.T) {
	if LogsSchema != 1 {
		t.Errorf("LogsSchema = %d, want 1", LogsSchema)
	}
	want := sample()
	body, err := EncodeBatch(want)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var got Batch
	if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read plainly: %+v, %v\nwant %+v", got, err, want)
	}

	doc, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeBatch(bytes.NewReader(pack(t, bytes.NewReader(doc)))); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("written plainly: %+v, %v\nwant %+v", got, err, want)
	}
}

func TestBatch_masked(t *testing.T) {
	for masked, field := range map[int]string{0: "", 2: `,"masked":2`} {
		b := Batch{Schema: LogsSchema, Containers: []ContainerLines{{ID: "c1", Lines: []Line{{Text: "x", Masked: true}}}}, Masked: masked}
		body, err := EncodeBatch(b)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"schema":1,"containers":[{"id":"c1","name":"","image":"","runtime":"","lines":[` +
			`{"ts":"0001-01-01T00:00:00Z","n":0,"stream":"","text":"x"}]}]` + field + "}\n"
		if string(raw) != want {
			t.Errorf("%d masked: got %swant %s", masked, raw, want)
		}
		if got, err := DecodeBatch(bytes.NewReader(body)); err != nil || got.Masked != masked || got.Lines() != 1 {
			t.Errorf("%d masked: came back as %+v, %v", masked, got, err)
		}
	}
}

func TestBatch_journal(t *testing.T) {
	ts := time.Date(2026, 12, 24, 10, 0, 0, 123456000, time.UTC)
	want := Batch{Schema: LogsSchema, Containers: []ContainerLines{{ID: JournalIDPrefix + "kernel", Name: "kernel",
		Runtime: RuntimeJournal, Lines: []Line{{TS: ts, N: 1 << 40, Stream: StreamJournal, Text: "x", Level: "warn"}}}}}
	body, err := EncodeBatch(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeBatch(bytes.NewReader(body)); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	var s StreamCursors
	pos := want.Containers[0].Lines[0].Pos()
	if s.Set(StreamJournal, pos); s != (StreamCursors{Stdout: pos}) || s.Of(StreamJournal) != pos {
		t.Errorf("the journal's cursor lies in %+v, want it in the stdout slot", s)
	}
}

// An older agent sends no count, a newer one may send fields this hub does not know.
func TestDecodeBatch_otherVersions(t *testing.T) {
	for name, tc := range map[string]struct {
		doc    string
		masked int
	}{
		"older": {`{"schema":1,"containers":[{"id":"c1","lines":[{"n":0,"text":"x"}]}]}`, 0},
		"newer": {`{"schema":1,"containers":[{"id":"c1","lines":[{"n":0,"text":"x","new":1}]}],"masked":1,"new":{"a":1}}`, 1},
	} {
		got, err := DecodeBatch(bytes.NewReader(pack(t, strings.NewReader(tc.doc))))
		if err != nil || got.Masked != tc.masked || got.Lines() != 1 {
			t.Errorf("%s: got %+v, %v, want %d masked", name, got, err, tc.masked)
		}
	}
}

// numbered is a batch no other number has.
func numbered(n int) Batch {
	b := sample()
	b.Containers[0].ID = fmt.Sprint(n)
	b.Containers[1].Lines[0].Text = strings.Repeat(fmt.Sprintf("text %d ", n), 1+n%50)
	return b
}

func TestEncodeBatch_ownSlice(t *testing.T) {
	first, err := EncodeBatch(numbered(1))
	if err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(first)
	for n := range 10 {
		if _, err := EncodeBatch(numbered(n + 2)); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(first, before) {
		t.Error("a later EncodeBatch wrote into an earlier one's result")
	}
}

// Compressors and decompressors are shared; one that a broken input or batch has gone through is as good as new.
func TestBatch_concurrent(t *testing.T) {
	broken := sample()
	broken.Containers[1].Lines[0].TS = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // JSON takes no such year
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 50 {
				want := numbered(100*g + i)
				body, err := EncodeBatch(want)
				if err != nil {
					t.Errorf("encode: %v", err)
					return
				}
				if _, err := EncodeBatch(broken); err == nil {
					t.Error("a broken batch was encoded")
				}
				for _, in := range [][]byte{nil, []byte("not gzip"), body[:len(body)/2]} {
					if _, err := DecodeBatch(bytes.NewReader(in)); err == nil {
						t.Errorf("%d broken bytes were decoded", len(in))
					}
				}
				if got, err := DecodeBatch(bytes.NewReader(body)); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("got %+v, %v\nwant %+v", got, err, want)
					return
				}
			}
		})
	}
	wg.Wait()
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
