// Package journal reads the host's systemd journal through a journalctl child process and turns its warnings and errors
// into log lines. Not with a reader of our own: the file format grows with systemd (compression, compact mode), and
// journalctl follows it.
package journal

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

// DefaultCommand is where the agent's image has journalctl.
const DefaultCommand = "/usr/bin/journalctl"

const (
	// maxEntry is the longest entry read, as JSON: binary data takes up to four bytes there for one. Longer ones are
	// skipped, whatever they are.
	maxEntry = 4 << 20
	// readBuffer is the read-ahead; what is longer is put together from pieces.
	readBuffer = 64 << 10
	// stderrTail is how much of the end of journalctl's stderr is kept for the error, stderrLine how much of the
	// beginning of a line of it for a complaint.
	stderrTail = 512
	stderrLine = 512
	// reapWait bounds the wait for the pipes of a child that is gone, should something else hold them open.
	reapWait = 5 * time.Second
)

// Options say what to read.
type Options struct {
	Command string    // "" = DefaultCommand
	Dir     string    // the journal directory, as journald lays it out
	Since   time.Time // the first entry's time, exact to the second
	Entry   func()    // if set, called for every entry read, before emit and whatever its level
	// Complaint, if set, is called for each line journalctl writes to stderr while it runs: a file it cannot read it only
	// names there, and waits on. On a goroutine of its own, never after Follow has returned.
	Complaint func(line string)
}

// Source is what wrote an entry: a unit, the kernel, or a program without a unit of its own.
type Source struct{ ID, Name string }

// Follow reads the system journal from Since on, then what is added, and calls emit for each line of level warn or
// error, in the journal's order. Entry and emit are called on the caller's goroutine. Follow returns emit's error when
// emit failed, ctx's when ctx ended, else why journalctl ended: it never does on its own. The child is gone by then.
func Follow(ctx context.Context, opt Options, emit func(Source, agentwire.Line) error) error {
	if err := findJournal(opt.Dir); err != nil {
		return err
	}
	ctx, kill := context.WithCancel(ctx)
	defer kill()
	// --merge, although there is only one journal: without it --follow shows nothing but the newest boot (measured,
	// systemd 257, --boot=all does not help), and what a host logged last before a reboot would be lost.
	args := []string{"-D", opt.Dir, "--system", "--merge", "--follow", "--no-tail", "--all",
		"--since=@" + strconv.FormatInt(opt.Since.Unix(), 10), "-o", "json", "--output-fields=" + outputFields}
	cmd := exec.CommandContext(ctx, commandOf(opt), args...) //nolint:gosec // G204: no shell, a path of the operator's
	cmd.WaitDelay = reapWait
	fault := &stderr{complaint: opt.Complaint}
	cmd.Stderr = fault
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("start journalctl: %w", err)
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("start journalctl: %w", err)
	}
	var emitErr error
	readErr := readEntries(out, func(doc []byte) error {
		emitErr = handle(doc, opt.Entry, emit)
		return emitErr
	})
	ended := ctx.Err()
	if readErr != nil {
		kill() // it still runs
	}
	waitErr := cmd.Wait()
	switch {
	case emitErr != nil:
		return emitErr
	case ended != nil:
		return ended
	case ctx.Err() != nil && readErr == nil: // ctx ended while the child did
		return ctx.Err()
	case readErr != nil:
		return fmt.Errorf("read from journalctl: %w", readErr)
	}
	return exitError(waitErr, fault.String())
}

func commandOf(opt Options) string {
	if opt.Command == "" {
		return DefaultCommand
	}
	return opt.Command
}

// findJournal reports why dir holds no system journal. With --merge journalctl waits in silence for the first file, and
// a wrong mount would look like a host without problems.
func findJournal(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var fault error
	for _, e := range entries {
		if isSystemJournal(e.Name()) {
			return nil
		}
		if !e.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, e.Name())) // the machine id
		if err != nil {
			fault = err
		}
		for _, f := range files {
			if isSystemJournal(f.Name()) {
				return nil
			}
		}
	}
	if fault != nil {
		return fault
	}
	return fmt.Errorf("no system journal in %s", dir)
}

func isSystemJournal(name string) bool {
	return strings.HasPrefix(name, "system") && strings.HasSuffix(name, ".journal")
}

// exitError is the error for a journalctl that ended by itself, with its own words.
func exitError(waitErr error, stderr string) error {
	how := "journalctl ended"
	if waitErr != nil {
		how += ": " + waitErr.Error()
	}
	if stderr != "" {
		how += ": " + stderr
	}
	return errors.New(how)
}

// handle passes one entry on.
func handle(doc []byte, read func(), emit func(Source, agentwire.Line) error) error {
	e, ok := parse(doc)
	if read != nil {
		read()
	}
	if !ok {
		return nil
	}
	src, lines := e.lines()
	for _, l := range lines {
		if err := emit(src, l); err != nil {
			return err
		}
	}
	return nil
}

// readEntries calls each for every line of r, without its end, until r ends (nil) or each fails (its error). A line over
// maxEntry comes as nil. One without an end was cut off and does not count.
func readEntries(r io.Reader, each func(doc []byte) error) error {
	br := bufio.NewReaderSize(r, readBuffer)
	var long []byte // the pieces so far of a line longer than the buffer
	tooLong := false
	for {
		piece, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if tooLong = tooLong || len(long)+len(piece) > maxEntry; tooLong {
				long = nil
			} else {
				long = append(long, piece...)
			}
			continue
		}
		if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
			return nil
		} else if err != nil {
			return err
		}
		doc := piece
		switch {
		case tooLong || len(long)+len(piece) > maxEntry:
			doc = nil
		case long != nil:
			doc = append(long, piece...)
		}
		long, tooLong = nil, false // one long entry must not hold its memory for good
		if err := each(bytes.TrimSuffix(doc, []byte("\n"))); err != nil {
			return err
		}
	}
}

// stderr passes on each whole line written to it and keeps the end of everything. For one writer, read after it is done.
type stderr struct {
	complaint func(line string) // may be nil
	line      []byte            // the beginning of the one being written
	end       []byte
}

func (s *stderr) Write(p []byte) (int, error) {
	s.end = append(s.end, p[max(0, len(p)-stderrTail):]...)
	s.end = append(s.end[:0], s.end[max(0, len(s.end)-stderrTail):]...)
	for rest := p; s.complaint != nil && len(rest) > 0; {
		piece, behind, whole := bytes.Cut(rest, []byte("\n"))
		s.line = append(s.line, piece[:min(len(piece), stderrLine-len(s.line))]...)
		if whole {
			if line := oneLine(s.line); line != "" {
				s.complaint(line)
			}
			s.line = s.line[:0]
		}
		rest = behind
	}
	return len(p), nil
}

// String is the end of the text on one line.
func (s *stderr) String() string { return oneLine(s.end) }

func oneLine(text []byte) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(string(text), "")), " ")
}
