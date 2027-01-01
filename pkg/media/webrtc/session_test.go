package webrtc

import (
	"context"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

func TestConfigFromRTCSessionMapsDirectiveFields(t *testing.T) {
	t.Parallel()

	config := ConfigFromRTCSession(alexaapimodels.RTCSessionInitiate{
		SessionID: "synthetic-session", SessionDomain: "SmartHome-LiveView", KeyExchange: "DTLS", TrickleICE: false,
		ICEServers: []alexaapimodels.RTCICEServer{{URL: "stun:synthetic.invalid:3478", Username: "u", Credential: "c"}},
		MediaStreams: alexaapimodels.RTCMediaStreams{
			BundlePolicy: "max-bundle",
			Audio:        alexaapimodels.RTCMediaStream{Direction: "SEND_RECEIVE"},
			Video:        alexaapimodels.RTCMediaStream{Direction: "RECEIVE_ONLY"},
			Data:         []alexaapimodels.RTCDataChannel{{Label: "live-view-data-channel"}},
		},
	})

	if len(config.ICEServers) != 1 || config.ICEServers[0].URL != "stun:synthetic.invalid:3478" ||
		config.ICEServers[0].Credential != "c" ||
		config.DataChannelLabel != "live-view-data-channel" ||
		config.AudioDirection != "SEND_RECEIVE" || config.VideoDirection != "RECEIVE_ONLY" ||
		config.BundlePolicy != "max-bundle" {
		t.Fatalf("unexpected mapped config: %+v", config)
	}
}

func TestPionSessionCreatesLiveViewOfferAndAcceptsAnswer(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	viewer, err := NewSession(ctx, Config{
		BundlePolicy:     "max-bundle",
		DataChannelLabel: "live-view-data-channel",
		GatherTimeout:    2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = viewer.Close() })

	offerSDP, err := viewer.CreateOffer(ctx)
	if err != nil {
		t.Fatal(err)
	}

	offerDescription, err := DescribeSDP(offerSDP)
	if err != nil {
		t.Fatal(err)
	}

	if len(offerDescription.Media) != 3 || !offerDescription.DataChannelPresent ||
		offerDescription.Media[0].Direction != "recvonly" ||
		offerDescription.Media[1].Direction != "recvonly" {
		t.Fatalf("unexpected live-view offer: %+v", offerDescription)
	}

	remote, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = remote.Close() })

	if err := remote.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offerSDP}); err != nil {
		t.Fatal(err)
	}

	answer, err := remote.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := remote.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}

	if err := viewer.SetAnswer(answer.SDP); err != nil {
		t.Fatal(err)
	}

	if viewer.OfferSDP() != offerSDP {
		t.Fatal("offer SDP was not retained")
	}

	stats := viewer.Stats()
	if stats.DataChannelState != "new" && stats.DataChannelState != "connecting" {
		t.Fatalf("unexpected initial data channel state: %q", stats.DataChannelState)
	}
}
