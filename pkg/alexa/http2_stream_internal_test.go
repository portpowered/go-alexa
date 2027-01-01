package alexa

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"maps"
	"net"
	"strings"
	"testing"
	"time"

	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

const streamTestTimeout = 5 * time.Second

// update is one rendering update whose single feature property is an ON power state.
func update(t *testing.T, metric, endpoint string) map[string]string {
	t.Helper()

	metadata, err := json.Marshal(map[string]any{
		"metricName": metric,
		"payload": map[string]any{
			"data": map[string]any{"features": []any{map[string]any{
				"name": "power",
				"properties": []any{map[string]any{
					"name": "powerState", "powerStateValue": "ON", "timeOfSample": "2025-12-02T05:17:49Z",
				}},
			}}},
			"entity": map[string]any{"id": endpoint},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return map[string]string{"resourceMetadata": string(metadata)}
}

func directiveLine(t *testing.T, namespace, name string, updates ...map[string]string) string {
	t.Helper()

	line, err := json.Marshal(map[string]any{"directive": map[string]any{
		"header":  map[string]string{"namespace": namespace, "name": name, "messageId": "synthetic-message"},
		"payload": map[string]any{"renderingUpdates": updates},
	}})
	if err != nil {
		t.Fatal(err)
	}

	return string(line) + "\n"
}

func TestUnknownUpdateKeepsItsReadableNeighbors(t *testing.T) {
	t.Parallel()

	connection := http2Connection()

	t.Cleanup(func() { _ = connection.Close() })

	lines := directiveLine(t, "Alexa.Mobile.Push", "RenderUpdate",
		update(t, "EndpointDoorbell", "synthetic-door"),
		update(t, alexamodels.EventMetricNameEndpointPower, "synthetic-light"),
		map[string]string{"resourceMetadata": "not JSON"},
	) + directiveLine(t, "Alexa.Camera.LiveViewController", "StopLiveView") + "{broken\n"
	reader := bufio.NewReader(strings.NewReader(lines))

	events, open := connection.readStreamEvents(reader)
	if !open || len(events) != 1 || events[0].EndpointID != "synthetic-light" {
		t.Fatalf("the readable update was lost: %+v", events)
	}

	for range 2 {
		events, open = connection.readStreamEvents(reader)
		if !open || len(events) != 0 {
			t.Fatalf("unexpected result: %v %+v", open, events)
		}
	}

	want := map[string]int{
		"EndpointDoorbell": 1, "Alexa.Camera.LiveViewController/StopLiveView": 1, skippedKindUnreadable: 2,
	}
	if got := connection.Skipped(); !maps.Equal(got, want) {
		t.Fatalf("skipped = %v, want %v", got, want)
	}
}

func TestSkippedKindsAreBounded(t *testing.T) {
	t.Parallel()

	connection := http2Connection()

	t.Cleanup(func() { _ = connection.Close() })

	for i := range skippedKindLimit + 2 {
		connection.countSkipped(strings.Repeat("k", i+1))
	}

	got := connection.Skipped()
	if len(got) != skippedKindLimit+1 || got[skippedKindOther] != 2 {
		t.Fatalf("%d kinds, %d of them other", len(got), got[skippedKindOther])
	}
}

// serveSilently accepts the event stream and every ping request, and then never answers
// an HTTP/2 PING frame, like a peer behind a connection that died without a reset.
func serveSilently(connection net.Conn) {
	preface := make([]byte, len(http2.ClientPreface))

	_, err := io.ReadFull(connection, preface)
	if err != nil {
		return
	}

	framer := http2.NewFramer(connection, connection)

	err = framer.WriteSettings()
	if err != nil {
		return
	}

	for {
		frame, err := framer.ReadFrame()
		if err != nil {
			return
		}

		headers, ok := frame.(*http2.HeadersFrame)
		if !ok {
			continue
		}

		var block strings.Builder

		_ = hpack.NewEncoder(&block).WriteField(hpack.HeaderField{Name: ":status", Value: "200", Sensitive: false})

		var answer http2.HeadersFrameParam

		answer.StreamID, answer.BlockFragment, answer.EndHeaders = headers.StreamID, []byte(block.String()), true

		err = framer.WriteHeaders(answer)
		if err != nil {
			return
		}
	}
}

func TestSilentlyDeadConnectionEndsTheStream(t *testing.T) {
	t.Parallel()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		accepted, acceptErr := listener.Accept()
		if acceptErr == nil {
			defer func() { _ = accepted.Close() }()

			serveSilently(accepted)
		}
	}()

	connection := http2Connection(WithAuthority("events.synthetic.test"), WithTokenGetter(
		func(context.Context) (string, error) { return "synthetic-token", nil },
	))

	t.Cleanup(func() { _ = connection.Close() })

	if connection.transport.ReadIdleTimeout <= 0 || connection.transport.ReadIdleTimeout >= keepaliveInterval ||
		connection.transport.PingTimeout <= 0 {
		t.Fatal("a silent connection would go unnoticed")
	}

	connection.transport.ReadIdleTimeout = 50 * time.Millisecond
	connection.transport.PingTimeout = 50 * time.Millisecond
	connection.transport.DialTLSContext = func(ctx context.Context, _, _ string, _ *tls.Config) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp", listener.Addr().String())
	}

	err = connection.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	received := make(chan error, 1)

	go func() {
		_, receiveErr := connection.Receive()
		received <- receiveErr
	}()

	select {
	case err = <-received:
		if err == nil {
			t.Fatal("a dead connection delivered an event")
		}
	case <-time.After(streamTestTimeout):
		t.Fatal("the dead connection was not noticed")
	}
}
