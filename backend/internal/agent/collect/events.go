package collect

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Event is a change of one container's life.
type Event struct{ Action, ID string } // Action: "start" | "die" | "destroy"

// eventsPath asks for exactly the events Event describes.
var eventsPath = "/events?" + url.Values{
	"filters": {`{"type":["container"],"event":["start","die","destroy"]}`}}.Encode()

// Events follows the runtime's container events and calls emit for each. It returns ctx's error when ctx ended,
// otherwise why the stream broke (io.EOF wrapped included): the caller reconnects and reconciles with List.
func (r *Runtime) Events(ctx context.Context, emit func(Event)) error {
	err := r.readEvents(ctx, emit)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("socket %s: events: %w", r.socket, err)
}

// readEvents runs one events request; it never returns nil.
func (r *Runtime) readEvents(ctx context.Context, emit func(Event)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+eventsPath, nil)
	if err != nil {
		return err
	}
	resp, err := r.stream.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var e struct {
			Type   string `json:"Type"`
			Action string `json:"Action"`
			Actor  struct {
				ID string `json:"ID"`
			} `json:"Actor"`
			// Older daemons know only these.
			Status string `json:"status"`
			ID     string `json:"id"`
		}
		if err := dec.Decode(&e); err != nil {
			return err
		}
		ev := Event{Action: cmp.Or(e.Action, e.Status), ID: cmp.Or(e.Actor.ID, e.ID)}
		if ev.ID == "" || e.Type != "" && e.Type != "container" {
			continue
		}
		switch ev.Action {
		case "start", "die", "destroy":
			emit(ev)
		}
	}
}
