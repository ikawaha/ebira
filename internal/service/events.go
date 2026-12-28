package service

import (
	"context"
	"sync"
	"time"

	gennotes "github.com/ikawaha/ebira/gen/notes"
)

// subscriberBuffer is the number of events buffered per subscriber. A
// subscriber that falls further behind is disconnected; clients reload the note
// list after reconnecting, so no change is lost.
const subscriberBuffer = 64

// broker fans out note events to subscribers.
type broker struct {
	mu     sync.Mutex
	subs   map[chan *gennotes.NoteEvent]struct{}
	closed bool
	done   chan struct{} // closed with the broker
}

func newBroker() *broker {
	return &broker{subs: map[chan *gennotes.NoteEvent]struct{}{}, done: make(chan struct{})}
}

// subscribe registers a subscriber. The returned channel is closed when the
// subscriber is too slow, when the broker is closed, or when cancel is called.
func (b *broker) subscribe() (ch <-chan *gennotes.NoteEvent, cancel func()) {
	c := make(chan *gennotes.NoteEvent, subscriberBuffer)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		close(c)
		return c, func() {}
	}
	b.subs[c] = struct{}{}
	return c, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[c]; ok {
			delete(b.subs, c)
			close(c)
		}
	}
}

func (b *broker) publish(typ string, ids ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		ev := &gennotes.NoteEvent{Type: typ, ID: &id}
		for c := range b.subs {
			select {
			case c <- ev:
			default:
				delete(b.subs, c)
				close(c)
			}
		}
	}
}

// publishAll sends an event that is not about a single note.
// publishNotebooks sends an event of typ for each notebook of nbs.
func (b *broker) publishNotebooks(typ string, nbs ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, nb := range nbs {
		ev := &gennotes.NoteEvent{Type: typ, Notebook: &nb}
		for c := range b.subs {
			select {
			case c <- ev:
			default:
				delete(b.subs, c)
				close(c)
			}
		}
	}
}

func (b *broker) publishAll(typ string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ev := &gennotes.NoteEvent{Type: typ}
	for c := range b.subs {
		select {
		case c <- ev:
		default:
			delete(b.subs, c)
			close(c)
		}
	}
}

// close disconnects all subscribers and rejects new ones.
func (b *broker) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		close(b.done)
	}
	b.closed = true
	for c := range b.subs {
		delete(b.subs, c)
		close(c)
	}
}

// pingEvery is how often a quiet event stream gets a ping event. Clients that
// hear nothing for longer take the stream for dead and connect again: a
// stream can die without closing, such as when a web view stops the network
// of a hidden window, and then no change would come until a reload. The ping
// also lets the server find a client that is gone, as its writes fail.
var pingEvery = 30 * time.Second

func (s *Notes) Events(ctx context.Context, _ *gennotes.EventsPayload, stream gennotes.EventsServerStream) error {
	ch, cancel := s.events.subscribe()
	defer cancel()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	// The response headers are written with the first event, so send one
	// right away to let the client know the stream is open.
	if err := stream.SendWithContext(ctx, &gennotes.NoteEvent{Type: eventReady}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ping.C:
			if err := stream.SendWithContext(ctx, &gennotes.NoteEvent{Type: eventPing}); err != nil {
				return err
			}
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.SendWithContext(ctx, ev); err != nil {
				return err
			}
			ping.Reset(pingEvery) // a stream with events needs no ping
		}
	}
}
