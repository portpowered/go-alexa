package alexa_test

import (
	"encoding/json"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

func TestAVSPublicModelsAndDirectiveMappings(t *testing.T) {
	t.Parallel()

	// Keep every public AVS projection referenced from a concrete test boundary.
	_ = []any{
		alexaapimodels.SendEventRequest{}, alexaapimodels.SendEventResponse{},
		alexaapimodels.Directive{}, alexaapimodels.DirectiveHeader{},
		alexaapimodels.ViewerCapabilities{}, alexaapimodels.ViewerCapability{},
		alexaapimodels.LiveViewStartRequest{}, alexaapimodels.LiveViewSessionPayload{},
		alexaapimodels.StartLiveViewDirective{}, alexaapimodels.LiveViewFailedDirective{},
		alexaapimodels.RTCICEServer{}, alexaapimodels.RTCMediaStream{}, alexaapimodels.RTCDataChannel{},
		alexaapimodels.RTCMediaStreams{}, alexaapimodels.RTCSessionInitiate{},
		alexaapimodels.RTCSessionDescription{}, alexaapimodels.OfferGeneratedForSessionRequest{},
		alexaapimodels.PeerConnectionDirective{}, alexaapimodels.FirstFrameRenderedRequest{},
		alexaapimodels.PTZAdjustRangePayload{}, alexaapimodels.PTZDirectiveHeader{},
		alexaapimodels.PTZDirective{}, alexaapimodels.PTZDirectiveContainer{},
	}

	startPayload := json.RawMessage(`{"sessionId":"synthetic-session","sessionType":"SINGLEVIEW","requestId":"synthetic-request","role":"VIEWER"}`)
	start, err := alexa.ParseStartLiveViewDirective(alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{
			Namespace: "Alexa.Camera.LiveViewController", Name: "StartLiveView", MessageID: "synthetic-message",
		},
		Payload: startPayload,
	})
	if err != nil {
		t.Fatal(err)
	}

	if start.SessionID != "synthetic-session" || start.RequestID != "synthetic-request" || start.Role != "VIEWER" {
		t.Fatalf("unexpected StartLiveView mapping: %+v", start)
	}

	failure, err := alexa.ParseLiveViewFailedDirective(alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{
			Namespace: "Alexa.Camera.LiveViewController", Name: "RequestStartLiveViewFailed",
		},
		Payload: json.RawMessage(`{"requestId":"synthetic-request","error":{"code":"BUSY","message":"synthetic failure"}}`),
	})
	if err != nil || failure.Code != "BUSY" || failure.Message != "synthetic failure" {
		t.Fatalf("unexpected live-view failure mapping: %+v %v", failure, err)
	}

	initiate, err := alexa.ParseRTCSessionInitiate(alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{
			Namespace: "Alexa.RTCSessionController", Name: "InitiateSession", CorrelationToken: "synthetic-correlation",
		},
		Payload: json.RawMessage(`{
			"sessionId":"synthetic-session","sessionDomain":"SmartHome-LiveView","keyExchange":"DTLS","trickleICE":false,
			"iceServers":[{"url":"stun:synthetic.invalid:3478","username":"synthetic-user","credential":"synthetic-credential"}],
			"mediaStreams":{"bundlePolicy":"max-bundle","audio":{"direction":"SEND_RECEIVE"},"video":{"direction":"RECEIVE_ONLY"},"data":[{"label":"live-view-data-channel"}]}
		}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	if initiate.SessionID != "synthetic-session" || initiate.SessionDomain != "SmartHome-LiveView" ||
		initiate.KeyExchange != "DTLS" || initiate.TrickleICE ||
		len(initiate.ICEServers) != 1 || initiate.ICEServers[0].URL != "stun:synthetic.invalid:3478" ||
		initiate.MediaStreams.Audio.Direction != "SEND_RECEIVE" ||
		initiate.MediaStreams.Video.Direction != "RECEIVE_ONLY" ||
		initiate.MediaStreams.Data[0].Label != "live-view-data-channel" {
		t.Fatalf("unexpected RTCSC initiation mapping: %+v", initiate)
	}

	peer, err := alexa.ParsePeerConnectionDirective(alexaapimodels.Directive{
		Header:  alexaapimodels.DirectiveHeader{Namespace: "Alexa.RTCSessionController", Name: "StartPeerConnection"},
		Payload: json.RawMessage(`{"sessionId":"synthetic-session","sessionDomain":"SmartHome-LiveView","answer":{"format":"SDP","value":"v=0\r\n"}}`),
	})
	if err != nil || peer.AnswerValue() != "v=0\r\n" || peer.Answer == nil || peer.Answer.Format != "SDP" {
		t.Fatalf("unexpected peer connection mapping: %+v %v", peer, err)
	}

	if _, err := alexa.ParseStartLiveViewDirective(alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{Namespace: "Alexa.Camera.LiveViewController", Name: "StartLiveView"},
	}); err == nil {
		t.Fatal("empty directive payload was accepted")
	}
}
