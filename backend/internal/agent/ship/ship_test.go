package ship

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/agent"
	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/config"
	"github.com/trick77/smaug/internal/agentwire"
)

func TestRun_shipsInBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true), state("b", true))
		p := launch(t, hub, rt, nil)
		readers := rt.opened()
		if len(readers) != 2 {
			t.Fatalf("readers: %s", describe(readers))
		}
		a, b := readers[0], readers[1]
		if a.id != "a" {
			a, b = b, a
		}
		start := time.Now()
		a.lines <- line(1)
		synctest.Wait() // in the buffer
		b.lines <- line(2)
		a.lines <- line(3)
		synctest.Wait()
		if posts, _ := hub.sent(); len(posts) != 0 {
			t.Fatalf("sent before the batch was due: %+v", posts)
		}
		time.Sleep(agentwire.BatchAge)
		synctest.Wait()
		posts, at := hub.sent()
		want := agentwire.Batch{Schema: agentwire.LogsSchema, Containers: []agentwire.ContainerLines{
			{ID: "a", Name: "n-a", Image: "i-a", Runtime: "docker", Lines: []agentwire.Line{line(1), line(3)}},
			{ID: "b", Name: "n-b", Image: "i-b", Runtime: "docker", Lines: []agentwire.Line{line(2)}},
		}}
		if len(posts) != 1 || !reflect.DeepEqual(posts[0], want) || at[0].Sub(start) != agentwire.BatchAge {
			t.Fatalf("posts %+v at %v, want one after %s: %+v", posts, at, agentwire.BatchAge, want)
		}
		a.lines <- line(4)
		time.Sleep(agentwire.BatchAge)
		synctest.Wait()
		if got := hub.texts("a"); !slices.Equal(got, []string{"line 1", "line 3", "line 4"}) {
			t.Errorf("a's lines %q", got)
		}
		// A line about a batch would be the next batch.
		if p.log.String() != "" {
			t.Errorf("accepted batches are logged:\n%s", p.log)
		}
	})
}

func TestRun_batchAge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const age = 2 * time.Second
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		launch(t, hub, rt, func(o *Options) { o.BatchAge = age })
		a := rt.open(t, "a", true)
		start := time.Now()
		a.lines <- line(1)
		time.Sleep(time.Minute)
		synctest.Wait()
		if posts, at := hub.sent(); len(posts) != 1 || at[0].Sub(start) != age {
			t.Errorf("%d posts at %v, want one %s after %s", len(posts), at, age, start)
		}
	})
}

func TestRun_hubRefusesForNow(t *testing.T) {
	busy := &client.StatusError{Code: http.StatusServiceUnavailable, RetryAfter: 30 * time.Second}
	long := &client.StatusError{Code: http.StatusServiceUnavailable, RetryAfter: time.Hour}
	status := func(code int) error { return &client.StatusError{Code: code} }
	for name, tc := range map[string]struct {
		errs  []error
		waits []time.Duration
	}{
		"retry after":      {[]error{busy, busy}, []time.Duration{30 * time.Second, 30 * time.Second}},
		"retry after, cap": {[]error{long}, []time.Duration{5 * time.Minute}},
		"answer lost":      {[]error{errDown}, []time.Duration{time.Second}},
		"backoff": {[]error{client.ErrUnauthorized, errDown, status(500), status(503), status(302), status(404), errDown,
			errDown}, []time.Duration{1e9, 2e9, 4e9, 8e9, 16e9, 32e9, 60e9, 60e9}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub, rt := &fakeHub{}, newRuntime(state("a", true))
				hub.answer = func(_ context.Context, attempt int) error {
					if attempt <= len(tc.errs) {
						return tc.errs[attempt-1]
					}
					return nil
				}
				p := launch(t, hub, rt, nil)
				a := rt.open(t, "a", true)
				a.lines <- line(1)
				time.Sleep(agentwire.BatchAge)
				synctest.Wait()
				a.lines <- line(2) // while the first batch waits
				time.Sleep(10 * time.Minute)
				synctest.Wait()

				posts, at := hub.sent()
				if len(posts) != len(tc.errs)+2 {
					t.Fatalf("%d posts, want %d", len(posts), len(tc.errs)+2)
				}
				for i, want := range tc.waits {
					if !reflect.DeepEqual(posts[i+1], posts[0]) {
						t.Errorf("post %d is not the first batch again: %+v", i+1, posts[i+1])
					}
					if got := at[i+1].Sub(at[i]); got < want || got > want*11/10 {
						t.Errorf("wait %d = %s, want %s to 10 %% more", i, got, want)
					}
				}
				if got := hub.texts("a"); !slices.Equal(got, []string{"line 1", "line 2"}) {
					t.Errorf("accepted %q", got)
				}
				if _, notes := p.Status(); notes != nil {
					t.Errorf("notes %q for a batch that arrived", notes)
				}
				// One line when it starts failing, one when it works again.
				if log := p.log.String(); strings.Count(log, "\n") != 2 || strings.Count(log, "level=WARN") != 1 ||
					!strings.Contains(log, "works again") {
					t.Errorf("log:\n%s", log)
				}
			})
		})
	}
}

func TestRun_hubRefusesForGood(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		hub.answer = func(_ context.Context, attempt int) error {
			switch attempt {
			case 1:
				return &client.StatusError{Code: http.StatusBadRequest, Body: "schema"}
			case 2:
				return &client.StatusError{Code: http.StatusRequestEntityTooLarge, Body: "too large"}
			}
			return nil
		}
		p := launch(t, hub, rt, nil)
		a := rt.open(t, "a", true)
		for i, n := range []int{2, 1, 1} { // lines per batch
			for j := range n {
				a.lines <- line(10*i + j)
			}
			time.Sleep(agentwire.BatchAge)
			synctest.Wait()
		}
		if got := hub.texts("a"); !slices.Equal(got, []string{"line 20"}) {
			t.Errorf("accepted %q, want the third batch only", got)
		}
		_, notes := p.Status()
		if want := "2 batches (3 lines) refused by the hub, last: hub answered status 413: too large"; len(notes) != 1 ||
			notes[0] != want {
			t.Errorf("notes %q, want %q", notes, want)
		}
		if n := strings.Count(p.log.String(), "level=ERROR"); n != 2 {
			t.Errorf("%d errors logged, want 2:\n%s", n, p.log)
		}
	})
}

// With the hub away the readers stop at the limit, the hello goes on, and nothing is lost.
func TestRun_bufferFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const perContainer, limit = 6000, 300 << 10
		hub, rt := &fakeHub{answer: down}, newRuntime(state("a", true), state("b", true))
		written, texts := lines(perContainer)
		rt.written["a"], rt.written["b"] = written, written
		p := launch(t, hub, rt, func(o *Options) { o.Buffer = limit })

		hellos := make(chan agentwire.Hello, 100)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go agent.Run(ctx, func(_ context.Context, h agentwire.Hello) error { hellos <- h; return nil },
			func(ctx context.Context) agentwire.Hello {
				return agent.Collect(ctx, config.Config{}, nil, "v", p.Status, nil)
			}, p.opt.Log)

		time.Sleep(5 * time.Minute)
		synctest.Wait()
		p.buf.mu.Lock()
		size, held := p.buf.size, len(p.buf.entries)
		p.buf.mu.Unlock()
		if size > limit || size < limit-1000 || held >= 2*perContainer {
			t.Errorf("%d bytes in %d lines buffered, want just under %d", size, held, limit)
		}
		if n := len(hellos); n < 5 {
			t.Errorf("%d hellos in 5 minutes with a full buffer", n)
		}
		if looks := rt.looks(); looks < 10 {
			t.Errorf("%d looks in 5 minutes, the supervisor waits for the buffer", looks)
		}
		if posts, _ := hub.sent(); len(posts) == 0 {
			t.Error("the hub was never asked")
		}

		hub.setAnswer(nil)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		for _, id := range []string{"a", "b"} {
			if got := hub.texts(id); !slices.Equal(got, texts) {
				t.Errorf("%s: %d lines arrived, want all %d once and in order", id, len(got), perContainer)
			}
		}
		if p.buf.size != 0 || p.buf.text != 0 {
			t.Errorf("the empty buffer counts %d bytes, %d of text", p.buf.size, p.buf.text)
		}
	})
}

func TestRun_lastFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		written, texts := lines(3)
		rt.written["a"] = written
		p := launch(t, hub, rt, nil)
		synctest.Wait()
		start := time.Now()
		p.stop()
		if got := hub.texts("a"); !slices.Equal(got, texts) || time.Since(start) != 0 {
			t.Errorf("flushed %q after %s, want %q at once", got, time.Since(start), texts)
		}
	})
}

func TestRun_lastFlushIsBounded(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(context.Context, int) error
		posts  int
		want   time.Duration
	}{
		"hub hangs":   {func(ctx context.Context, _ int) error { <-ctx.Done(); return ctx.Err() }, 1, flushTimeout},
		"hub refuses": {down, 2, 0}, // the one before the stop, and the last try
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub, rt := &fakeHub{answer: tc.answer}, newRuntime(state("a", true))
				rt.written["a"] = []agentwire.Line{line(1)}
				p := launch(t, hub, rt, nil)
				time.Sleep(agentwire.BatchAge)
				synctest.Wait()
				start := time.Now()
				p.stop()
				if d := time.Since(start); d != tc.want {
					t.Errorf("stopped after %s, want %s", d, tc.want)
				}
				if posts, _ := hub.sent(); len(posts) != tc.posts {
					t.Errorf("%d posts, want %d", len(posts), tc.posts)
				}
				if !strings.Contains(p.log.String(), "unsent lines") {
					t.Errorf("the line left behind is not mentioned:\n%s", p.log)
				}
			})
		})
	}
}

// consistent fails the test unless b's sums fit its entries.
func consistent(t *testing.T, b *buffer, taken int) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	size, text, takenText := 0, 0, 0
	for i, e := range b.entries {
		size += e.cost()
		text += len(e.line.Text)
		if i < taken {
			takenText += len(e.line.Text)
		}
	}
	if b.size != size || b.text != text || b.taken != taken || b.takenText != takenText {
		t.Fatalf("size %d, text %d, taken %d with %d; want %d, %d, %d with %d", b.size, b.text, b.taken, b.takenText,
			size, text, taken, takenText)
	}
}

// blocked is an answer that waits for a value on the returned channel, or its closing.
func blocked(then func(attempt int) error) (answer func(context.Context, int) error, release chan struct{}) {
	release = make(chan struct{})
	return func(ctx context.Context, attempt int) error {
		select {
		case <-release:
			return then(attempt)
		case <-ctx.Done():
			return ctx.Err()
		}
	}, release
}

func accept(int) error { return nil }

func TestSender_oneInFlightOneAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const batches = 5
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		answer, release := blocked(accept)
		hub.answer = answer
		written, texts := fullLines(batches * perFull)
		rt.written["a"] = written
		p := launch(t, hub, rt, nil)
		for i := range batches {
			synctest.Wait()
			if posts, _ := hub.sent(); len(posts) != i+1 {
				t.Fatalf("%d posts after %d answers, want %d", len(posts), i, i+1)
			}
			consistent(t, p.buf, min(2, batches-i)*perFull)
			release <- struct{}{}
		}
		synctest.Wait()
		consistent(t, p.buf, 0)
		if got := hub.texts("a"); !slices.Equal(got, texts) {
			t.Errorf("%d lines arrived, want all %d once and in order", len(got), len(texts))
		}
		if hub.mostOpen != 1 {
			t.Errorf("%d posts at once", hub.mostOpen)
		}
	})
}

// A line that comes while a batch is on its way waits no longer than any other, whether the answer comes before or
// after its time.
func TestSender_lineBehindABatch(t *testing.T) {
	for name, answered := range map[string]time.Duration{"answer first": agentwire.BatchAge / 2,
		"answer later": 3 * agentwire.BatchAge} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub, rt := &fakeHub{}, newRuntime(state("a", true))
				answer, release := blocked(accept)
				hub.answer = answer
				launch(t, hub, rt, nil)
				a := rt.open(t, "a", true)
				a.lines <- line(1)
				time.Sleep(agentwire.BatchAge)
				synctest.Wait()
				pushed := time.Now()
				a.lines <- line(2)
				time.Sleep(answered)
				close(release)
				time.Sleep(time.Minute)
				synctest.Wait()
				if got := hub.texts("a"); !slices.Equal(got, []string{"line 1", "line 2"}) {
					t.Fatalf("accepted %q", got)
				}
				if _, at := hub.sent(); at[1].Sub(pushed) != max(answered, agentwire.BatchAge) {
					t.Errorf("sent after %s, answer after %s", at[1].Sub(pushed), answered)
				}
			})
		})
	}
}

func TestSender_stoppedWithABatchAhead(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(context.Context, int) error
		posts  int
		want   time.Duration
	}{
		"in flight":      {func(ctx context.Context, _ int) error { <-ctx.Done(); return ctx.Err() }, 1, flushTimeout},
		"last try fails": {down, 2, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub, rt := &fakeHub{answer: tc.answer}, newRuntime(state("a", true))
				rt.written["a"], _ = fullLines(2 * perFull)
				p := launch(t, hub, rt, nil)
				synctest.Wait()
				consistent(t, p.buf, 2*perFull)
				start := time.Now()
				p.stop() // a goroutine left over would fail the bubble
				if d := time.Since(start); d != tc.want {
					t.Errorf("stopped after %s, want %s", d, tc.want)
				}
				if posts, _ := hub.sent(); len(posts) != tc.posts {
					t.Errorf("%d posts, want %d", len(posts), tc.posts)
				}
				if n := p.buf.lines(); n != 2*perFull || !strings.Contains(p.log.String(), fmt.Sprintf("lines=%d", n)) {
					t.Errorf("%d lines left, want both batches' %d, and logged:\n%s", n, 2*perFull, p.log)
				}
			})
		})
	}
}

func TestSender_refusedWithABatchAhead(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub, rt := &fakeHub{}, newRuntime(state("a", true))
				answer, release := blocked(func(attempt int) error {
					if attempt == 1 {
						return &client.StatusError{Code: code}
					}
					return nil
				})
				hub.answer = answer
				const second = 10
				written, texts := fullLines(perFull + second)
				rt.written["a"] = written
				p := launch(t, hub, rt, nil)
				time.Sleep(agentwire.BatchAge)
				synctest.Wait()
				consistent(t, p.buf, perFull+second)
				close(release)
				synctest.Wait()
				consistent(t, p.buf, 0)
				if posts, _ := hub.sent(); len(posts) != 2 {
					t.Errorf("%d posts, want 2", len(posts))
				}
				if got := hub.texts("a"); !slices.Equal(got, texts[perFull:]) {
					t.Errorf("%d lines accepted, want the second batch's %d", len(got), second)
				}
				want := fmt.Sprintf("1 batches (%d lines) refused by the hub, last: hub answered status %d", perFull, code)
				if _, notes := p.Status(); !slices.Equal(notes, []string{want}) {
					t.Errorf("notes %q, want %q", notes, want)
				}
			})
		})
	}
}

func TestSender_drainWithABatchAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		answer, release := blocked(accept)
		hub.answer = answer
		written, texts := fullLines(3*perFull + 10)
		rt.written["a"] = written
		p := launch(t, hub, rt, nil)
		synctest.Wait()
		consistent(t, p.buf, 2*perFull)
		start := time.Now()
		stopped := make(chan struct{})
		go func() { defer close(stopped); p.stop() }()
		synctest.Wait() // it drains
		close(release)
		<-stopped
		if d := time.Since(start); d != 0 {
			t.Errorf("stopped after %s, want at once", d)
		}
		if got := hub.texts("a"); !slices.Equal(got, texts) {
			t.Errorf("%d lines arrived, want all %d once and in order", len(got), len(texts))
		}
		consistent(t, p.buf, 0)
	})
}

func TestSender_retriesTheSameBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		hub.answer = func(_ context.Context, attempt int) error {
			if attempt == 1 {
				return &client.StatusError{Code: http.StatusServiceUnavailable}
			}
			return nil
		}
		rt.written["a"], _ = fullLines(2 * perFull)
		launch(t, hub, rt, nil)
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(hub.bodies) != 3 || !bytes.Equal(hub.bodies[0], hub.bodies[1]) || bytes.Equal(hub.bodies[1], hub.bodies[2]) {
			t.Errorf("%d posts, want the first batch twice, then the second", len(hub.bodies))
		}
	})
}

// A batch that cannot be encoded is a failed post: no tight loop (the bubble's clock would stand still), no loss.
func TestSender_encodingFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{}, newRuntime(state("a", true))
		bad := line(1)
		bad.TS = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // JSON takes no such year
		rt.written["a"] = []agentwire.Line{bad}
		p := launch(t, hub, rt, nil)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		p.stop()
		if posts, _ := hub.sent(); len(posts) != 0 || p.buf.lines() != 1 {
			t.Errorf("%d posts, %d lines left, want none and 1", len(posts), p.buf.lines())
		}
		if _, notes := p.Status(); notes != nil || strings.Count(p.log.String(), "level=WARN") != 1 {
			t.Errorf("notes %q, want none and one warning:\n%s", notes, p.log)
		}
	})
}

func TestBuffer_removeWithABatchAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const held = 3 * perFull
		written, _ := fullLines(held + 1)
		b, src := newBuffer(held*(agentwire.MaxLineBytes+entryCost), 0), &source{id: "a"}
		for _, l := range written[:held] {
			if err := b.push(t.Context(), src, l); err != nil {
				t.Fatal(err)
			}
		}
		pushed := make(chan error, 1)
		go func() { pushed <- b.push(t.Context(), src, written[held]) }()
		next := func(from, want, taken int) {
			t.Helper()
			batch, n, ok := b.next(t.Context(), nil)
			if !ok || n != want || !slices.Equal(batch.Containers[0].Lines, written[from:from+want]) {
				t.Fatalf("batch of %d, %v, want the %d lines from %d on", n, ok, want, from)
			}
			consistent(t, b, taken)
		}
		next(0, perFull, perFull)
		next(perFull, perFull, 2*perFull)
		synctest.Wait()
		if len(pushed) != 0 {
			t.Fatal("pushed into a full buffer")
		}
		b.remove(perFull)
		if err := <-pushed; err != nil {
			t.Fatal(err)
		}
		consistent(t, b, perFull)
		next(2*perFull, perFull, 2*perFull)
		b.remove(perFull)
		consistent(t, b, perFull)
		start := time.Now()
		next(held, 1, perFull+1) // not full: due by its own age
		if d := time.Since(start); d != agentwire.BatchAge {
			t.Errorf("the last line was due after %s", d)
		}
		b.remove(perFull)
		consistent(t, b, 1)
		b.remove(1)
		consistent(t, b, 0)
		if b.lines() != 0 {
			t.Errorf("%d lines left", b.lines())
		}
	})
}

func TestStatus_reached(t *testing.T) {
	s := New(Options{}).status
	a, b := stream{"a", agentwire.StreamStdout}, stream{"b", agentwire.StreamStderr}
	mark := line(5).TS
	expect := func(when string, ids ...string) {
		t.Helper()
		errs, _ := s.get()
		if got := slices.Sorted(maps.Keys(errs)); !slices.Equal(got, ids) || s.steps.Load() != int64(len(ids)) {
			t.Errorf("%s: steps of %q, counted %d, want %q", when, got, s.steps.Load(), ids)
		}
	}
	s.reached(a, mark)
	expect("no step")
	s.wentBack(a, clockStep{mark: mark, back: 1})
	s.wentBack(a, clockStep{mark: mark, back: 2})
	s.wentBack(b, clockStep{mark: mark, back: 1})
	s.reached(a, mark)
	expect("not past the mark", "a", "b")
	s.reached(a, mark.Add(1))
	expect("a past the mark", "b")
	s.reached(a, mark.Add(2))
	expect("a again", "b")
	s.forget("b")
	expect("b forgotten")
}

// Each batch counts the masked lines it holds, not those of the batch ahead or still in the buffer.
func TestBuffer_countsMasked(t *testing.T) {
	drain := make(chan struct{})
	close(drain)
	for name, tc := range map[string]struct {
		entries int
		masked  []int // which entries
		want    []int // per batch
	}{
		"one batch":   {3, []int{0, 2}, []int{2}},
		"two batches": {agentwire.BatchLines + 5, []int{0, agentwire.BatchLines - 1, agentwire.BatchLines, agentwire.BatchLines + 2, agentwire.BatchLines + 4}, []int{2, 3}},
		"none":        {3, nil, []int{0}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBuffer(64<<20, 0)
			for i := range tc.entries {
				l := agentwire.Line{Masked: slices.Contains(tc.masked, i)}
				if err := b.push(t.Context(), &source{id: fmt.Sprint(i % 2)}, l); err != nil {
					t.Fatal(err)
				}
			}
			var got []int
			for {
				batch, _, ok := b.next(t.Context(), drain)
				if !ok {
					break
				}
				got = append(got, batch.Masked)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("masked per batch %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuffer_batchLimits(t *testing.T) {
	src := func(i int) *source { return &source{id: fmt.Sprint(i)} }
	big := strings.Repeat("x", agentwire.MaxLineBytes)
	for name, tc := range map[string]struct {
		entries int
		src     func(i int) *source
		text    string
		want    int
	}{
		"bytes":      {100, func(int) *source { return src(0) }, big, agentwire.BatchBytes / agentwire.MaxLineBytes},
		"lines":      {agentwire.BatchLines + 5, func(int) *source { return src(0) }, "", agentwire.BatchLines},
		"containers": {agentwire.BatchLines, src, "", agentwire.MaxBatchContainers},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBuffer(64<<20, 0)
			for i := range tc.entries {
				if err := b.push(t.Context(), tc.src(i), agentwire.Line{Text: tc.text}); err != nil {
					t.Fatal(err)
				}
			}
			// Due at once: full.
			batch, n, ok := b.next(t.Context(), nil)
			if !ok || n != tc.want || batch.Lines() != n {
				t.Fatalf("batch of %d (%d lines), %v, want %d", n, batch.Lines(), ok, tc.want)
			}
			if b.lines() != tc.entries {
				t.Errorf("%d lines left before remove, want all %d", b.lines(), tc.entries)
			}
			b.remove(n)
			if left := tc.entries - n; b.lines() != left || b.size != left*(entryCost+len(tc.text)) {
				t.Errorf("%d lines, %d bytes after remove, want %d lines", b.lines(), b.size, left)
			}
		})
	}
}
