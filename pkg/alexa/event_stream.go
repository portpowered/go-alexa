package alexa

import (
	"context"
	"sync"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

// EventStream is a session-owned event connection object. It can be created,
// used, and closed independently of the reusable Client and of other streams
// opened by the same Session.
type EventStream struct {
	session    *Session
	conn       *HTTP2Connection
	directives chan *alexaapimodels.Directive
	done       chan struct{}
	mu         sync.Mutex
	closed     bool
	closeErr   error
}

// OpenEventStream opens an independent HTTP/2 event stream owned by this
// account session. The Client itself never stores an active connection.
func (s *Session) OpenEventStream(ctx context.Context) (*EventStream, error) {
	if _, err := s.accessTokenForRequest(ctx); err != nil {
		return nil, err
	}

	stream := &EventStream{
		session:    s,
		directives: make(chan *alexaapimodels.Directive, directiveBufferSize),
		done:       make(chan struct{}),
	}

	conn, err := s.newEventConnection(stream.directives)
	if err != nil {
		return nil, err
	}

	err = conn.Connect(ctx)
	if err != nil {
		_ = conn.Close()

		return nil, &alexaapimodels.ConnectionError{Message: "failed to connect", Err: err}
	}

	stream.conn = conn

	return stream, nil
}

// SendEvent posts an event over this stream's session-owned connection and
// returns directives carried by the synchronous response.
func (e *EventStream) SendEvent(
	ctx context.Context,
	req alexaapimodels.SendEventRequest,
) (*alexaapimodels.SendEventResponse, error) {
	return e.conn.SendEvent(ctx, req)
}

// Receive returns the next parsed endpoint event from this stream.
func (e *EventStream) Receive() (*alexaapimodels.Event, error) {
	return e.conn.Receive()
}

// NextDirective returns the next raw directive delivered on the downchannel or
// as a synchronous event POST response.
func (e *EventStream) NextDirective(ctx context.Context) (*alexaapimodels.Directive, error) {
	select {
	case directive := <-e.directives:
		return directive, nil
	case <-e.done:
		return nil, alexaapimodels.NewClosedError("event stream is closed")
	case <-ctx.Done():
		return nil, &alexaapimodels.NetworkError{Message: "next directive canceled", Err: ctx.Err()}
	}
}

// Close closes this stream and its underlying connection without affecting
// other streams owned by the same session.
func (e *EventStream) Close() error {
	e.mu.Lock()
	if e.closed {
		err := e.closeErr
		e.mu.Unlock()
		return err
	}
	e.closed = true
	e.mu.Unlock()

	close(e.done)
	err := e.conn.Close()
	e.session.untrackEventConnection(e.conn)

	e.mu.Lock()
	e.closeErr = err
	e.mu.Unlock()

	return err
}
