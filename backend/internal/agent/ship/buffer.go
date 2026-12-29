package ship

import (
	"context"
	"sync"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

// entryCost is what a buffered line counts beyond its text: the entry itself, the slack of the growing queue and of
// the text's allocation. Without it empty lines would be free.
const entryCost = 192

// source is where a line comes from: a ContainerLines without its lines.
type source struct{ id, name, image, runtime string }

type entry struct {
	src  *source
	line agentwire.Line
	at   time.Time // when it was pushed
}

func (e entry) cost() int { return len(e.line.Text) + entryCost }

// buffer is the queue between all readers and the one sender. It never drops a line: a full one blocks push, and next
// leaves the lines in until remove. The first entries may be in batches already, which next hands out in advance.
type buffer struct {
	limit int
	age   time.Duration // how long a line waits for others
	wake  chan struct{} // cap 1: a batch may be due earlier than next thinks

	mu        sync.Mutex
	entries   []entry
	size      int           // sum of cost()
	text      int           // sum of the text bytes
	taken     int           // how many of the first entries next has handed out
	takenText int           // their text bytes
	space     chan struct{} // closed and replaced by remove
}

// newBuffer makes an empty buffer; an age of 0 or less is agentwire.BatchAge.
func newBuffer(limit int, age time.Duration) *buffer {
	if age <= 0 {
		age = agentwire.BatchAge
	}
	return &buffer{limit: limit, age: age, wake: make(chan struct{}, 1), space: make(chan struct{})}
}

// push appends l and blocks while it does not fit. The error is ctx's; l is not in the buffer then.
func (b *buffer) push(ctx context.Context, src *source, l agentwire.Line) error {
	e := entry{src: src, line: l}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		space := b.tryPush(e)
		if space == nil {
			return nil
		}
		select {
		case <-space:
		case <-ctx.Done():
		}
	}
}

// tryPush appends e and returns nil, or returns the channel that closes when there is space again. An empty buffer
// takes any line: one above the limit would block for ever.
func (b *buffer) tryPush(e entry) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) > 0 && b.size+e.cost() > b.limit {
		return b.space
	}
	e.at = time.Now()
	b.entries = append(b.entries, e)
	b.size += e.cost()
	b.text += len(e.line.Text)
	if len(b.entries)-b.taken == 1 || b.full() {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// full reports whether a whole batch is there, not counting what is taken.
func (b *buffer) full() bool {
	return b.text-b.takenText >= agentwire.BatchBytes || len(b.entries)-b.taken >= agentwire.BatchLines
}

// next waits until a batch is due and returns it with the number of its lines, which stay in the buffer until
// remove(n); called again before that, it goes on behind them. Once drain is closed every line is due. ok is false
// when ctx ended, or drain is closed and nothing left to take.
func (b *buffer) next(ctx context.Context, drain <-chan struct{}) (batch agentwire.Batch, n int, ok bool) {
	for {
		draining := closed(drain)
		wait, waiting := b.due()
		switch {
		case ctx.Err() != nil || draining && !waiting:
			return agentwire.Batch{}, 0, false
		case waiting && (draining || wait <= 0):
			batch, n = b.take()
			return batch, n, true
		}
		var due <-chan time.Time
		if waiting {
			due = time.After(wait)
		}
		select {
		case <-ctx.Done():
		case <-drain:
		case <-b.wake:
		case <-due:
		}
	}
}

// due is how long the first line not taken may still wait for others, and whether there is one.
func (b *buffer) due() (wait time.Duration, waiting bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case len(b.entries) == b.taken:
		return 0, false
	case b.full():
		return 0, true
	}
	return b.age - time.Since(b.entries[b.taken].at), true
}

// take builds a batch from the first lines not taken yet, within the batch limits, grouped by container.
func (b *buffer) take() (agentwire.Batch, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch := agentwire.Batch{Schema: agentwire.LogsSchema}
	index := map[source]int{}
	n, text := 0, 0
	for _, e := range b.entries[b.taken:] {
		if n == agentwire.BatchLines || n > 0 && text+len(e.line.Text) > agentwire.BatchBytes {
			break
		}
		i, known := index[*e.src]
		if !known {
			if i = len(batch.Containers); i == agentwire.MaxBatchContainers {
				break
			}
			index[*e.src] = i
			batch.Containers = append(batch.Containers, agentwire.ContainerLines{
				ID: e.src.id, Name: e.src.name, Image: e.src.image, Runtime: e.src.runtime})
		}
		batch.Containers[i].Lines = append(batch.Containers[i].Lines, e.line)
		if e.line.Masked {
			batch.Masked++
		}
		n++
		text += len(e.line.Text)
	}
	b.taken += n
	b.takenText += text
	return batch, n
}

// remove drops the first n lines, a batch of next's, and lets blocked pushes try again.
func (b *buffer) remove(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.entries[:n] {
		b.size -= e.cost()
		b.text -= len(e.line.Text)
		b.takenText -= len(e.line.Text)
	}
	b.taken -= n
	clear(b.entries[:n]) // the array lives on, the texts must not
	b.entries = b.entries[n:]
	if len(b.entries) == 0 {
		b.entries = nil
	}
	close(b.space)
	b.space = make(chan struct{})
}

// lines is how many lines the hub does not have yet, the taken ones included.
func (b *buffer) lines() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
