package journal

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/agentwire"
)

// fakeDir makes this binary a journalctl: the directory holds what it writes and how it ends.
const fakeDir = "JOURNAL_TEST_FAKE_DIR"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeDir); dir != "" {
		os.Exit(fakeJournalctl(dir))
	}
	os.Exit(m.Run())
}

func fakeJournalctl(dir string) int {
	_ = os.WriteFile(filepath.Join(dir, "args"), []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	out, _ := os.ReadFile(filepath.Join(dir, "stdout"))
	_, _ = os.Stdout.Write(out)
	fault, _ := os.ReadFile(filepath.Join(dir, "stderr"))
	_, _ = os.Stderr.Write(fault)
	code, err := os.ReadFile(filepath.Join(dir, "exit"))
	if err != nil {
		time.Sleep(10 * time.Minute) // follows until it is killed; ends some day should the test die
	}
	n, _ := strconv.Atoi(string(code))
	return n
}

// fake prepares a journalctl that writes stdout and stderr, then ends with exit, or follows when that is empty.
func fake(t *testing.T, stdout, stderr, exit string) (opt Options, dir string) {
	t.Helper()
	dir = t.TempDir()
	files := map[string]string{"stdout": stdout, "stderr": stderr, "system.journal": ""}
	if exit != "" {
		files["exit"] = exit
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(fakeDir, dir)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Options{Command: self, Dir: dir, Since: time.Unix(1798000000, 999)}, dir
}

// gone fails the test while the fake still exists, as a zombie too.
func gone(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the child %d is still there: %v", pid, err)
	}
}

type shipped struct {
	src  Source
	line agentwire.Line
}

func TestFollow_untilCancelled(t *testing.T) {
	info, warn := doc(1, `"PRIORITY":"6","MESSAGE":"fine"`), doc(2, `"PRIORITY":"4","MESSAGE":"hot"`)
	container := doc(3, `"PRIORITY":"3","MESSAGE":"x","CONTAINER_ID":"0123456789ab"`)
	opt, dir := fake(t, info+"\nnot json\n"+container+"\n"+warn+"\n", "", "")
	read := 0
	opt.Entry = func() { read++ }
	ctx, cancel := context.WithCancel(waittest.Context(t))
	defer cancel()
	var got []shipped
	err := Follow(ctx, opt, func(s Source, l agentwire.Line) error {
		got = append(got, shipped{s, l})
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Follow = %v, want the context's error", err)
	}
	gone(t, dir)
	want := []shipped{{Source{ID: "journal:journal", Name: "journal"}, agentwire.Line{TS: at(2), N: 16,
		Stream: agentwire.StreamJournal, Text: "hot", Level: "warn"}}}
	if !reflect.DeepEqual(got, want) || read != 4 {
		t.Errorf("%d entries read, shipped %+v, want 4 and %+v", read, got, want)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "-D " + dir + " --system --merge --follow --no-tail --all --since=@1798000000 -o json " +
		"--output-fields=MESSAGE,PRIORITY,_SYSTEMD_UNIT,SYSLOG_IDENTIFIER,_COMM,_TRANSPORT,CONTAINER_ID,CONTAINER_ID_FULL"; strings.ReplaceAll(
		string(args), "\n", " ") != want {
		t.Errorf("arguments %q, want %q", args, want)
	}
}

func TestFollow_emitFails(t *testing.T) {
	warn := doc(1, `"PRIORITY":"4","MESSAGE":"hot"`) + "\n"
	opt, dir := fake(t, warn+warn, "", "")
	fault, calls := errors.New("full"), 0
	err := Follow(waittest.Context(t), opt, func(Source, agentwire.Line) error { calls++; return fault })
	if !errors.Is(err, fault) || calls != 1 {
		t.Errorf("Follow = %v after %d calls, want emit's error after one", err, calls)
	}
	gone(t, dir)
}

func TestFollow_journalctlEnds(t *testing.T) {
	const denied = "No journal files were opened due to insufficient permissions."
	warn := doc(1, `"PRIORITY":"4","MESSAGE":"hot"`)
	for name, tc := range map[string]struct {
		stdout, stderr, exit, want string
		lines                      int
	}{
		"fault":         {"", denied + "\n", "1", "journalctl ended: exit status 1: " + denied, 0},
		"no words":      {"", "", "1", "journalctl ended: exit status 1", 0},
		"no fault":      {"", "", "0", "journalctl ended", 0},
		"after a line":  {warn + "\n", "a\nb\n", "2", "journalctl ended: exit status 2: a b", 1},
		"within a line": {warn + "\n" + warn, "", "0", "journalctl ended", 1},
		"many words": {"", strings.Repeat("x", 5*stderrTail) + "END", "1",
			"journalctl ended: exit status 1: " + strings.Repeat("x", stderrTail-3) + "END", 0},
	} {
		t.Run(name, func(t *testing.T) {
			opt, _ := fake(t, tc.stdout, tc.stderr, tc.exit)
			lines := 0
			err := Follow(waittest.Context(t), opt, func(Source, agentwire.Line) error { lines++; return nil })
			if err == nil || err.Error() != tc.want || lines != tc.lines {
				t.Errorf("Follow = %v after %d lines, want %q after %d", err, lines, tc.want, tc.lines)
			}
		})
	}
}

// journalctl names a file it cannot read and waits on.
func TestFollow_complains(t *testing.T) {
	const ignored = "Journal file /j/system.journal uses an unsupported feature, ignoring file."
	opt, dir := fake(t, "", ignored+"\n\n"+strings.Repeat("x", 2*stderrLine)+"\n", "")
	lines, ended := make(chan string, 9), make(chan error, 1)
	opt.Complaint = func(line string) { lines <- line }
	ctx, cancel := context.WithCancel(waittest.Context(t))
	defer cancel()
	go func() { ended <- Follow(ctx, opt, func(Source, agentwire.Line) error { return nil }) }()
	for _, want := range []string{ignored, strings.Repeat("x", stderrLine)} {
		if got := waittest.Recv(t, "a complaint", lines); got != want {
			t.Errorf("complaint %q, want %q", got, want)
		}
	}
	cancel()
	if err := waittest.Recv(t, "the end", ended); !errors.Is(err, context.Canceled) {
		t.Errorf("Follow = %v, want it to run until cancelled", err)
	}
	gone(t, dir)
}

func TestStderr_pieces(t *testing.T) {
	var got []string
	s := &stderr{complaint: func(line string) { got = append(got, line) }}
	for _, p := range []string{"on", "e\ntw", "o\nthree\ncut off"} {
		if n, err := s.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if want := []string{"one", "two", "three"}; !reflect.DeepEqual(got, want) || s.String() != "one two three cut off" {
		t.Errorf("complaints %q and the end %q, want %q", got, s, want)
	}
}

func TestFollow_doesNotStart(t *testing.T) {
	opt, dir := fake(t, "", "", "0")
	none := func(Source, agentwire.Line) error { return nil }
	opt.Command = filepath.Join(dir, "nothing")
	if err := Follow(waittest.Context(t), opt, none); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no journalctl: %v", err)
	}
	opt.Command = ""
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Follow(ctx, opt, none); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before: %v", err)
	}
}

// journalctl --merge would wait in silence.
func TestFollow_noJournal(t *testing.T) {
	opt, dir := fake(t, "", "", "0")
	none := func(Source, agentwire.Line) error { return nil }
	opt.Dir = filepath.Join(dir, "host")
	if err := Follow(waittest.Context(t), opt, none); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no directory: %v", err)
	}
	machine := filepath.Join(opt.Dir, "machine")
	if err := os.MkdirAll(machine, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine, "user-1000.journal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Follow(waittest.Context(t), opt, none); err == nil || err.Error() != "no system journal in "+opt.Dir {
		t.Errorf("no system journal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(machine, "system@1-2-3.journal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Follow(waittest.Context(t), opt, none); err == nil || err.Error() != "journalctl ended" {
		t.Errorf("an archived one: %v", err)
	}
}

func TestReadEntries(t *testing.T) {
	long, longest := strings.Repeat("a", 3*readBuffer), strings.Repeat("b", maxEntry-1)
	in := "one\n\n" + long + "\n" + longest + "\n" + longest + "b\n" + strings.Repeat("c", 2*maxEntry) + "\nlast\ncut off"
	var got []string
	err := readEntries(strings.NewReader(in), func(doc []byte) error { got = append(got, string(doc)); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"one", "", long, longest, "", "", "last"}; !reflect.DeepEqual(got, want) {
		sizes := make([]int, len(got))
		for i := range got {
			sizes[i] = len(got[i])
		}
		t.Errorf("lines of %d bytes, want one, empty, %d, %d, two skipped, last", sizes, len(long), len(longest))
	}
	fault := errors.New("broken")
	if err := readEntries(io.MultiReader(strings.NewReader("x"), failing{fault}), nil); !errors.Is(err, fault) {
		t.Errorf("a read error came back as %v", err)
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// What a real journald's files give, whichever compression: scripts/journal-fixtures.sh writes them.
func TestFollow_realJournal(t *testing.T) {
	command, err := exec.LookPath("journalctl")
	if err != nil {
		t.Skip("no journalctl")
	}
	line := func(seq, piece int, level, text string) agentwire.Line {
		ts := time.Unix(1798000000+int64(seq)-1, 0).UTC()
		switch {
		case seq == 1:
			ts = ts.Add(time.Microsecond)
		case seq > 18:
			ts = ts.Add(-2 * time.Second)
		case seq > 16: // three at one time
			ts = time.Unix(1798000015, 0).UTC()
		}
		return agentwire.Line{TS: ts, N: seq*8 + piece, Stream: agentwire.StreamJournal, Text: text, Level: level,
			Masked: strings.Contains(text, "<masked>")}
	}
	const sudo = "user : TTY=pts/0 ; PWD=/root ; USER=root ; COMMAND=<masked>"
	var want []shipped
	for _, w := range []struct {
		name string
		line agentwire.Line
	}{
		{"systemd", line(1, 0, "warn", "nginx.service: Failed with result exit-code.")}, // of the boot before
		{"docker.service", line(2, 0, "error", `time="2026-12-23T04:26:41.000000001Z" level=error `+
			`msg="[resolver] failed to query external DNS server" client-addr="udp:172.18.0.2:41873" `+
			`dns-server="udp:192.0.2.53:53" error="i/o timeout"`)},
		{"docker.service", line(3, 0, "warn", `time="2026-12-23T04:26:42.000000001Z" level=warning `+
			`msg="error locating sandbox id"`)},
		{"smartd.service", line(5, 0, "warn", "I/O size is not a multiple of the block size")},
		{"postfix@.service", line(6, 0, "error", "fatal: mail system is down")},
		{"edge.service", line(9, 0, "error", `{"@timestamp":"2026-12-23T04:26:48Z","log.level":"error",`+
			`"message":"upstream gone","ecs.version":"1.6.0"}`)},
		{"kernel", line(10, 0, "warn", "EXT4-fs warning (device sda1): checktime reached")},
		{"sudo", line(11, 0, "error", sudo)},
		{"backup.service", line(12, 0, "error", sudo)},
		{"smartd.service", line(13, 0, "error", "compressed: "+strings.Repeat("again and ", 200)+"end")},
		{"smartd.service", line(14, 0, "warn", "long: "+strings.Repeat("x", agentwire.MaxLineBytes-7))},
		{"smartd.service", line(14, 1, "warn", "é"+strings.Repeat("y", 2000))},
		{"smartd.service", line(15, 0, "warn", "bad bytes  in here")},
		{"smartd.service", line(16, 0, "warn", "same time, one")},
		{"smartd.service", line(17, 0, "warn", "same time, two")},
		{"cron.service", line(18, 0, "warn", "same time, other unit")},
		{"first", line(19, 0, "warn", "twice identified")},
		{"smartd.service", line(20, 0, "error", "the last one")},
	} {
		want = append(want, shipped{Source{ID: "journal:" + w.name, Name: w.name}, w.line})
	}
	for _, variant := range []string{"zstd", "lz4", "xz"} {
		t.Run(variant, func(t *testing.T) {
			dir := unpack(t, filepath.Join("testdata", variant+".journal.gz"))
			for from, want := range map[int64][]shipped{1798000000: want, 1798000015: want[len(want)-5:]} {
				ctx, cancel := context.WithCancel(waittest.Context(t))
				defer cancel()
				var got []shipped
				read := 0
				err := Follow(ctx, Options{Command: command, Dir: dir, Since: time.Unix(from, 0), Entry: func() { read++ }},
					func(s Source, l agentwire.Line) error {
						got = append(got, shipped{s, l})
						if l.Text == "the last one" {
							cancel()
						}
						return nil
					})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Follow = %v after %d entries, want until cancelled", err, read)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("from %d: %d entries read, shipped\n%swant\n%s", from, read, list(got), list(want))
				}
			}
		})
	}
}

func list(lines []shipped) string {
	var b strings.Builder
	for _, l := range lines {
		_, _ = fmt.Fprintf(&b, "%s %s %d %s %t %.120q (%d bytes)\n", l.src.ID, l.line.TS.Format(time.RFC3339Nano), l.line.N,
			l.line.Level, l.line.Masked, l.line.Text, len(l.line.Text))
	}
	return b.String()
}

// unpack lays a fixture out as journald does.
func unpack(t *testing.T, packed string) (dir string) {
	t.Helper()
	in, err := os.Open(packed)
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("no fixture")
	} else if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	zr, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	machine := filepath.Join(dir, strings.Repeat("4", 32))
	if err := os.Mkdir(machine, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine, "system.journal"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
