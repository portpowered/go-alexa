package alexa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

type sessionalEventTransport struct {
	mu         sync.Mutex
	active     int
	events     []string
	authErrors []string
}

func newSessionalEventTransport() *sessionalEventTransport {
	return &sessionalEventTransport{}
}

func (t *sessionalEventTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	if request.Header.Get("Authorization") != "Bearer synthetic-session-token" {
		t.authErrors = append(t.authErrors, request.URL.Path)
	}
	t.mu.Unlock()

	switch request.URL.Path {
	case "/v20160207/directives":
		reader, writer := io.Pipe()
		t.mu.Lock()
		t.active++
		t.mu.Unlock()
		go func() {
			<-request.Context().Done()
			_ = writer.Close()
			t.mu.Lock()
			t.active--
			t.mu.Unlock()
		}()
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader, Request: request}, nil
	case "/ping":
		return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	case "/v20160207/events":
		return t.eventResponse(request)
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	}
}

func (t *sessionalEventTransport) eventResponse(request *http.Request) (*http.Response, error) {
	event, err := decodeEventMetadata(request)
	if err != nil {
		return nil, err
	}

	t.mu.Lock()
	t.events = append(t.events, event.Namespace+"/"+event.Name)
	t.mu.Unlock()

	if event.Name == "RequestStartLiveView" {
		body := `{"directive":{"header":{"namespace":"Alexa.Camera.LiveViewController","name":"StartLiveView","messageId":"synthetic-start"},"payload":{"sessionId":"synthetic-session","sessionType":"SINGLEVIEW","requestId":"synthetic-request","role":"VIEWER"}}}`
		header := http.Header{"Content-Type": []string{"application/json"}}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	}

	return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
}

type decodedEvent struct {
	Namespace, Name, CorrelationToken string
}

func decodeEventMetadata(request *http.Request) (decodedEvent, error) {
	data, err := io.ReadAll(request.Body)
	if err != nil {
		return decodedEvent{}, err
	}

	reader := multipart.NewReader(bytes.NewReader(data), strings.TrimPrefix(request.Header.Get("Content-Type"), "multipart/form-data; boundary="))
	part, err := reader.NextPart()
	if err != nil {
		return decodedEvent{}, err
	}

	var envelope struct {
		Event struct {
			Header struct {
				Namespace        string `json:"namespace"`
				Name             string `json:"name"`
				CorrelationToken string `json:"correlationToken"`
			} `json:"header"`
		} `json:"event"`
	}
	if err := json.NewDecoder(part).Decode(&envelope); err != nil {
		return decodedEvent{}, err
	}

	return decodedEvent{
		Namespace:        envelope.Event.Header.Namespace,
		Name:             envelope.Event.Header.Name,
		CorrelationToken: envelope.Event.Header.CorrelationToken,
	}, nil
}

func (t *sessionalEventTransport) snapshot() (int, []string, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.active, append([]string(nil), t.events...), append([]string(nil), t.authErrors...)
}

func waitForActiveStreams(t *testing.T, transport *sessionalEventTransport, expected int) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		active, _, _ := transport.snapshot()
		if active == expected {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	active, _, _ := transport.snapshot()
	t.Fatalf("active streams = %d, want %d", active, expected)
}

func TestSessionOwnsIndependentEventStreams(t *testing.T) {
	t.Parallel()

	transport := newSessionalEventTransport()
	client, err := alexa.NewClient(alexa.WithEventAuthority("events.synthetic.test"), alexa.WithEventTransport(transport))
	if err != nil {
		t.Fatal(err)
	}

	session, err := client.NewSession(alexa.WithBearerToken("synthetic-session-token"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	first, err := session.OpenEventStream(ctx)
	if err != nil {
		t.Fatal(err)
	}

	second, err := session.OpenEventStream(ctx)
	if err != nil {
		t.Fatal(err)
	}

	waitForActiveStreams(t, transport, 2)

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	waitForActiveStreams(t, transport, 1)

	if _, err := second.SendEvent(ctx, alexaapimodels.SendEventRequest{
		Namespace: "Alexa.Camera.LiveViewController", Name: "RequestStopLiveView", PayloadVersion: "2.2",
		Payload: alexaapimodels.LiveViewSessionPayload{SessionID: "synthetic-session"},
	}); err != nil {
		t.Fatalf("independent stream was closed with another stream: %v", err)
	}

	if err := second.Close(); err != nil {
		t.Fatal(err)
	}

	waitForActiveStreams(t, transport, 0)

	_, events, authErrors := transport.snapshot()
	if len(authErrors) != 0 {
		t.Fatalf("stream requests lacked bearer authentication: %v", authErrors)
	}

	if len(events) != 1 || events[0] != "Alexa.Camera.LiveViewController/RequestStopLiveView" {
		t.Fatalf("unexpected posted events: %v", events)
	}
}

func TestLiveViewSessionSignalingStateAndIndependentClose(t *testing.T) {
	t.Parallel()

	transport := newSessionalEventTransport()
	client, err := alexa.NewClient(alexa.WithEventAuthority("events.synthetic.test"), alexa.WithEventTransport(transport))
	if err != nil {
		t.Fatal(err)
	}

	session, err := client.NewSession(alexa.WithBearerToken("synthetic-session-token"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	live, err := session.NewLiveViewSession(ctx, alexaapimodels.LiveViewStartRequest{
		SessionType: "SINGLEVIEW", Targets: []string{"amzn1.alexa.endpoint.synthetic-camera"},
		RequestID: "synthetic-request", DeviceRequestStartTime: "2027-01-01T00:00:00.000Z",
	})
	if err != nil {
		t.Fatal(err)
	}

	directive, err := live.NextDirective(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if directive.Header.Name != "StartLiveView" {
		t.Fatalf("unexpected first directive: %+v", directive)
	}

	if err := live.ProcessDirective(ctx, *directive); err != nil {
		t.Fatal(err)
	}

	if live.SessionID() != "synthetic-session" || live.StartDirective() == nil ||
		live.StartDirective().Role != "VIEWER" {
		t.Fatalf("live-view state was not updated: id=%q start=%+v", live.SessionID(), live.StartDirective())
	}

	initiate := alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{
			Namespace: "Alexa.RTCSessionController", Name: "InitiateSession", CorrelationToken: "synthetic-correlation",
		},
		Payload: json.RawMessage(`{"sessionId":"synthetic-session","sessionDomain":"SmartHome-LiveView","keyExchange":"DTLS","trickleICE":false,"iceServers":[{"url":"stun:synthetic.invalid:3478"}],"mediaStreams":{"bundlePolicy":"max-bundle","audio":{"direction":"SEND_RECEIVE"},"video":{"direction":"RECEIVE_ONLY"},"data":[{"label":"live-view-data-channel"}]}}`),
	}
	if err := live.ProcessDirective(ctx, initiate); err != nil {
		t.Fatal(err)
	}

	if live.RTCSessionInitiate() == nil || live.RTCSessionInitiate().SessionDomain != "SmartHome-LiveView" {
		t.Fatalf("RTCSC initiate state was not stored: %+v", live.RTCSessionInitiate())
	}

	offer := alexaapimodels.RTCSessionDescription{Format: "SDP", Value: "v=0\r\n"}
	if err := live.SendOffer(ctx, offer); err != nil {
		t.Fatal(err)
	}

	peerDirective := alexaapimodels.Directive{
		Header:  alexaapimodels.DirectiveHeader{Namespace: "Alexa.RTCSessionController", Name: "StartPeerConnection"},
		Payload: json.RawMessage(`{"sessionId":"synthetic-session","sessionDomain":"SmartHome-LiveView","answer":{"format":"SDP","value":"v=0\r\n"}}`),
	}
	if err := live.ProcessDirective(ctx, peerDirective); err != nil {
		t.Fatal(err)
	}

	if live.PeerConnection() == nil || live.PeerConnection().AnswerValue() != "v=0\r\n" {
		t.Fatalf("peer connection state was not stored: %+v", live.PeerConnection())
	}

	if err := live.RequestStop(ctx); err != nil {
		t.Fatal(err)
	}

	stopDirective := alexaapimodels.Directive{
		Header:  alexaapimodels.DirectiveHeader{Namespace: "Alexa.Camera.LiveViewController", Name: "StopLiveView"},
		Payload: json.RawMessage(`{"sessionId":"synthetic-session"}`),
	}
	if err := live.ProcessDirective(ctx, stopDirective); err != nil {
		t.Fatal(err)
	}

	if err := live.Close(); err != nil {
		t.Fatal(err)
	}

	waitForActiveStreams(t, transport, 0)

	replacement, err := session.OpenEventStream(ctx)
	if err != nil {
		t.Fatalf("closing a live-view session closed the account session: %v", err)
	}

	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}

	_, events, _ := transport.snapshot()
	joined := strings.Join(events, ",")
	for _, expected := range []string{
		"Alexa.Camera.LiveViewController/RequestStartLiveView",
		"Alexa.Camera.LiveViewController/LiveViewStarted",
		"Alexa.RTCSessionController/OfferGeneratedForSession",
		"Alexa.Camera.LiveViewController/RequestStopLiveView",
		"Alexa.Camera.LiveViewController/LiveViewStopped",
	} {
		if !strings.Contains(joined, expected) {
			t.Errorf("missing posted event %s in %v", expected, events)
		}
	}

	if _, err := session.NewLiveViewSession(ctx, alexaapimodels.LiveViewStartRequest{}); err == nil {
		t.Fatal("live-view request without targets was accepted")
	}
}
