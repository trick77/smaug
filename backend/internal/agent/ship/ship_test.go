package ship

import (
	"context"
	"fmt"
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
				return agent.Collect(ctx, config.Config{}, nil, "v", p.Status)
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
			b := newBuffer(64 << 20)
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
