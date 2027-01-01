// Package webrtc maps Alexa RTCSC live-view configuration onto a Pion WebRTC
// peering session and provides SDP and live-view data-channel transformations.
package webrtc

import (
	"time"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

// ICEServer is one STUN or TURN server used for a live-view peer connection.
type ICEServer struct {
	URL        string
	Username   string
	Credential string
}

// Config is the media configuration derived from an RTCSC InitiateSession
// directive or supplied directly by a caller.
type Config struct {
	ICEServers       []ICEServer
	BundlePolicy     string
	AudioDirection   string
	VideoDirection   string
	DataChannelLabel string
	GatherTimeout    time.Duration
}

// Stats is a privacy-preserving summary of one WebRTC live-view session.
type Stats struct {
	Connected           bool
	PeerConnectionState string
	FirstVideoRTP       bool
	FirstVideoRTPMs     int64
	FirstAudioRTP       bool
	FirstAudioRTPMs     int64
	VideoCodec          string
	AudioCodec          string
	VideoPackets        int
	AudioPackets        int
	DataChannelOpened   bool
	DataChannelState    string
	DataChannelReceived int
	DataChannelLastKind string
	PTZDirectivesSent   int
}

// ConfigFromRTCSession maps a public RTCSC InitiateSession payload to the
// WebRTC package configuration.
func ConfigFromRTCSession(initiate alexaapimodels.RTCSessionInitiate) Config {
	servers := make([]ICEServer, 0, len(initiate.ICEServers))
	for _, server := range initiate.ICEServers {
		servers = append(servers, ICEServer{
			URL:        server.URL,
			Username:   server.Username,
			Credential: server.Credential,
		})
	}

	label := "live-view-data-channel"
	if len(initiate.MediaStreams.Data) > 0 && initiate.MediaStreams.Data[0].Label != "" {
		label = initiate.MediaStreams.Data[0].Label
	}

	return Config{
		ICEServers:       servers,
		BundlePolicy:     initiate.MediaStreams.BundlePolicy,
		AudioDirection:   initiate.MediaStreams.Audio.Direction,
		VideoDirection:   initiate.MediaStreams.Video.Direction,
		DataChannelLabel: label,
		GatherTimeout:    6 * time.Second,
	}
}
