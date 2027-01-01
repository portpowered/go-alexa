//nolint:testpackage // Exercises private event transport correlation using paired synthetic replay.
package alexa

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	replay "github.com/portpowered/go-alexa/pkg/testing"
)

type avsReplayOperation struct {
	operation string
	status    int
	headers   http.Header
	body      string
	call      func(*Session) error
}

func avsReplayOperations(ctx context.Context) []avsReplayOperation {
	return []avsReplayOperation{
		{
			operation: "sendAVSEvent",
			status:    http.StatusOK,
			headers:   http.Header{"Content-Type": []string{"multipart/mixed; boundary=--synthetic-avs"}},
			body:      "------synthetic-avs\r\nContent-Type: application/json\r\n\r\n" + syntheticAVSDirectives() + "\r\n------synthetic-avs--\r\n",
			call: func(session *Session) error {
				response, err := session.SendEvent(ctx, alexaapimodels.SendEventRequest{
					Namespace:      liveViewNamespace,
					Name:           "RequestStartLiveView",
					MessageID:      "synthetic-event-message",
					PayloadVersion: liveViewPayloadVer,
					Payload: alexaapimodels.LiveViewStartRequest{
						SessionType:            "SINGLEVIEW",
						RequestID:              "synthetic-request",
						Targets:                []string{"amzn1.alexa.endpoint.synthetic-camera"},
						DeviceRequestStartTime: "2027-01-01T00:00:00.000Z",
					},
				})
				if err != nil {
					return err
				}

				if response.StatusCode != http.StatusOK || len(response.Directives) != 2 {
					return fmt.Errorf("unexpected AVS response: status=%d directives=%d", response.StatusCode, len(response.Directives))
				}

				start, err := ParseStartLiveViewDirective(response.Directives[0])
				if err != nil || start.SessionID != "synthetic-session" || start.Role != "VIEWER" {
					return fmt.Errorf("unexpected StartLiveView mapping: %+v %w", start, err)
				}

				initiate, err := ParseRTCSessionInitiate(response.Directives[1])
				if err != nil || initiate.SessionID != "synthetic-session" ||
					initiate.MediaStreams.Data[0].Label != "live-view-data-channel" ||
					initiate.ICEServers[0].URL != "stun:synthetic.invalid:3478" {
					return fmt.Errorf("unexpected InitiateSession mapping: %+v %w", initiate, err)
				}

				return nil
			},
		},
		{
			operation: "publishCapabilities",
			status:    http.StatusNoContent,
			headers:   http.Header{},
			body:      "",
			call: func(session *Session) error {
				return session.PublishViewerCapabilities(ctx, DefaultViewerCapabilities())
			},
		},
	}
}

// syntheticAVSDirectives keeps both synchronous directives on one line each so
// the body is deterministic for the synthetic replay fixture.
func syntheticAVSDirectives() string {
	start, _ := json.Marshal(map[string]any{
		"directive": map[string]any{
			"header": map[string]any{
				"namespace":      liveViewNamespace,
				"name":           "StartLiveView",
				"messageId":      "synthetic-start-message",
				"payloadVersion": liveViewPayloadVer,
			},
			"payload": map[string]any{
				"sessionId":   "synthetic-session",
				"requestId":   "synthetic-request",
				"sessionType": "SINGLEVIEW",
				"role":        "VIEWER",
			},
		},
	})
	initiate, _ := json.Marshal(map[string]any{
		"directive": map[string]any{
			"header": map[string]any{
				"namespace":        rtcSessionNamespace,
				"name":             "InitiateSession",
				"messageId":        "synthetic-initiate-message",
				"payloadVersion":   rtcSessionPayloadVer,
				"correlationToken": "synthetic-correlation",
			},
			"payload": map[string]any{
				"sessionId":     "synthetic-session",
				"sessionDomain": "SmartHome-LiveView",
				"keyExchange":   "DTLS",
				"trickleICE":    false,
				"iceServers": []any{
					map[string]any{"url": "stun:synthetic.invalid:3478", "username": "synthetic-user", "credential": "synthetic-credential"},
				},
				"mediaStreams": map[string]any{
					"bundlePolicy": "max-bundle",
					"audio":        map[string]any{"direction": "SEND_RECEIVE"},
					"video":        map[string]any{"direction": "RECEIVE_ONLY"},
					"data":         []any{map[string]any{"label": "live-view-data-channel"}},
				},
			},
		},
	})
	return string(start) + "\r\n" + string(initiate)
}

type avsReplayCapture struct {
	exchanges []replay.SyntheticExchange
}

func TestAVSPairedSyntheticReplay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	operations := avsReplayOperations(ctx)
	fixture := filepath.Join("..", "..", "tests", "replay", "fixtures", "synthetic", "alexa-avs.json")
	transport, player, capture := avsReplayTransport(t, fixture, operations)

	client, err := NewClient(
		WithEventAuthority("events.synthetic.test"),
		WithEventTransport(transport),
		WithAlexaAPIBaseURL("https://api.synthetic.test"),
		WithHTTPClient(&http.Client{Transport: transport}),
	)
	if err != nil {
		t.Fatal(err)
	}

	session, err := client.NewSession(WithBearerToken("synthetic-event-token"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	for _, operation := range operations {
		if err := operation.call(session); err != nil {
			t.Fatalf("%s: %v", operation.operation, err)
		}
	}

	if player != nil {
		if err := player.AssertConsumed(); err != nil {
			t.Fatal(err)
		}

		return
	}

	writeAVSReplayFixture(t, fixture, operations, capture.exchanges)
}

func avsReplayTransport(
	t *testing.T,
	fixture string,
	operations []avsReplayOperation,
) (http.RoundTripper, *replay.SyntheticReplay, *avsReplayCapture) {
	t.Helper()

	if os.Getenv("UPDATE_SYNTHETIC_REPLAY") == "1" {
		capture := &avsReplayCapture{exchanges: make([]replay.SyntheticExchange, 0, len(operations))}
		return avsRecordingTransport(t, operations, capture), nil, capture
	}

	player, err := replay.LoadSyntheticReplay(fixture)
	if err != nil {
		t.Fatal(err)
	}

	return player, player, nil
}

func avsRecordingTransport(
	t *testing.T,
	operations []avsReplayOperation,
	capture *avsReplayCapture,
) http.RoundTripper {
	t.Helper()

	return syntheticEventTransport(func(request *http.Request) (*http.Response, error) {
		if len(capture.exchanges) >= len(operations) {
			return nil, fmt.Errorf("unexpected AVS request after %d operations", len(capture.exchanges))
		}

		operation := operations[len(capture.exchanges)]
		pair, err := replay.RecordSyntheticExchange(operation.operation, request, operation.status, operation.headers, operation.body)
		if err != nil {
			return nil, fmt.Errorf("record AVS exchange: %w", err)
		}

		capture.exchanges = append(capture.exchanges, pair)
		response := eventResponse(operation.status, operation.body)
		response.Header = operation.headers.Clone()

		return response, nil
	})
}

func writeAVSReplayFixture(
	t *testing.T,
	fixture string,
	operations []avsReplayOperation,
	exchanges []replay.SyntheticExchange,
) {
	t.Helper()

	if len(exchanges) != len(operations) {
		t.Fatalf("recorded %d of %d", len(exchanges), len(operations))
	}

	if err := os.MkdirAll(filepath.Dir(fixture), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := replay.WriteSyntheticReplay(fixture, exchanges); err != nil {
		t.Fatal(err)
	}
}
