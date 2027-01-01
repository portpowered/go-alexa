package webrtc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

var (
	errEmptyConfig        = errors.New("webrtc: empty configuration")
	errEmptyOffer         = errors.New("webrtc: local offer was empty after ICE gathering")
	errOfferRequired      = errors.New("webrtc: create an offer before setting an answer")
	errDataChannelMissing = errors.New("webrtc: data channel is not available")
)

const (
	defaultGatherTimeout = 6 * time.Second
	dataChannelBuffer    = 8
)

// Session owns one Pion peer connection for a live-view media session. It is
// independent from the Alexa account Session and reusable Client.
type Session struct {
	pc           *webrtc.PeerConnection
	dc           *webrtc.DataChannel
	config       Config
	started      time.Time
	mu           sync.Mutex
	stats        Stats
	dcOpen       chan struct{}
	dcOpenClosed bool
	closed       bool
	closeErr     error
	offerSDP     string
}

// NewSession creates a Pion peer connection from config, attaches receive-only
// audio/video transceivers and the live-view data channel, and registers all
// callbacks before the caller creates an offer.
func NewSession(ctx context.Context, config Config) (*Session, error) {
	if len(config.ICEServers) == 0 && config.BundlePolicy == "" && config.DataChannelLabel == "" {
		return nil, errEmptyConfig
	}

	if config.DataChannelLabel == "" {
		config.DataChannelLabel = "live-view-data-channel"
	}

	if config.GatherTimeout <= 0 {
		config.GatherTimeout = defaultGatherTimeout
	}

	bundlePolicy := webrtc.BundlePolicyMaxBundle
	switch config.BundlePolicy {
	case "max-compat":
		bundlePolicy = webrtc.BundlePolicyMaxCompat
	case "balanced":
		bundlePolicy = webrtc.BundlePolicyBalanced
	case "", "max-bundle":
		bundlePolicy = webrtc.BundlePolicyMaxBundle
	}

	iceServers := make([]webrtc.ICEServer, 0, len(config.ICEServers))
	for _, server := range config.ICEServers {
		iceServer := webrtc.ICEServer{URLs: []string{server.URL}}
		if server.Username != "" {
			iceServer.Username = server.Username
			iceServer.Credential = server.Credential
		}

		iceServers = append(iceServers, iceServer)
	}

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{
		ICEServers:    iceServers,
		BundlePolicy:  bundlePolicy,
		RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire,
	})
	if err != nil {
		return nil, fmt.Errorf("webrtc: create peer connection: %w", err)
	}

	session := &Session{
		pc:      pc,
		config:  config,
		started: time.Now(),
		dcOpen:  make(chan struct{}),
		stats:   Stats{PeerConnectionState: pc.ConnectionState().String(), DataChannelState: "new"},
	}

	session.attachPeerCallbacks()

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		_ = pc.Close()

		return nil, fmt.Errorf("webrtc: add audio transceiver: %w", err)
	}

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		_ = pc.Close()

		return nil, fmt.Errorf("webrtc: add video transceiver: %w", err)
	}

	dc, err := pc.CreateDataChannel(config.DataChannelLabel, nil)
	if err != nil {
		_ = pc.Close()

		return nil, fmt.Errorf("webrtc: create live-view data channel: %w", err)
	}

	session.dc = dc
	session.attachDataChannel(dc)

	if ctx.Err() != nil {
		_ = pc.Close()
		return nil, ctx.Err()
	}

	return session, nil
}

func (s *Session) attachPeerCallbacks() {
	s.pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		s.mu.Lock()
		s.stats.PeerConnectionState = "ice:" + state.String()
		s.mu.Unlock()
	})

	s.pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		s.mu.Lock()
		s.stats.PeerConnectionState = state.String()
		if state == webrtc.PeerConnectionStateConnected {
			s.stats.Connected = true
		}
		s.mu.Unlock()
	})

	s.pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		kind := track.Kind()
		mimeType := track.Codec().MimeType

		s.mu.Lock()
		if kind == webrtc.RTPCodecTypeVideo {
			s.stats.VideoCodec = mimeType
		} else {
			s.stats.AudioCodec = mimeType
		}
		s.mu.Unlock()

		go func() {
			buffer := make([]byte, 1500)
			for {
				if _, _, readErr := track.Read(buffer); readErr != nil {
					return
				}

				s.mu.Lock()
				if kind == webrtc.RTPCodecTypeVideo {
					s.stats.VideoPackets++
					if !s.stats.FirstVideoRTP {
						s.stats.FirstVideoRTP = true
						s.stats.FirstVideoRTPMs = time.Since(s.started).Milliseconds()
					}
				} else {
					s.stats.AudioPackets++
					if !s.stats.FirstAudioRTP {
						s.stats.FirstAudioRTP = true
						s.stats.FirstAudioRTPMs = time.Since(s.started).Milliseconds()
					}
				}
				s.mu.Unlock()
			}
		}()
	})

	s.pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		s.attachDataChannel(dc)
	})
}

func (s *Session) attachDataChannel(dc *webrtc.DataChannel) {
	dc.OnOpen(func() {
		s.mu.Lock()
		s.stats.DataChannelOpened = true
		s.stats.DataChannelState = "open"
		if !s.dcOpenClosed {
			s.dcOpenClosed = true
			close(s.dcOpen)
		}
		s.mu.Unlock()
	})

	dc.OnClose(func() {
		s.mu.Lock()
		s.stats.DataChannelState = "closed"
		s.mu.Unlock()
	})

	dc.OnError(func(_ error) {
		s.mu.Lock()
		if s.stats.DataChannelState != "closed" {
			s.stats.DataChannelState = "error"
		}
		s.mu.Unlock()
	})

	dc.OnMessage(func(message webrtc.DataChannelMessage) {
		kind := "bytes"
		var envelope alexamodels.AVSDirectiveMessage
		if err := json.Unmarshal(message.Data, &envelope); err == nil &&
			envelope.Directive.Header.Name != "" {
			kind = envelope.Directive.Header.Namespace + "/" + envelope.Directive.Header.Name
		}

		s.mu.Lock()
		s.stats.DataChannelReceived++
		s.stats.DataChannelLastKind = kind
		s.mu.Unlock()
	})
}

// CreateOffer creates and sets a local offer, waits for non-trickle ICE
// gathering, and returns the complete SDP offer.
func (s *Session) CreateOffer(ctx context.Context) (string, error) {
	offer, err := s.pc.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("webrtc: create offer: %w", err)
	}

	if err := s.pc.SetLocalDescription(offer); err != nil {
		return "", fmt.Errorf("webrtc: set local description: %w", err)
	}

	timer := time.NewTimer(s.config.GatherTimeout)
	defer timer.Stop()

	select {
	case <-webrtc.GatheringCompletePromise(s.pc):
	case <-timer.C:
	case <-ctx.Done():
		return "", fmt.Errorf("webrtc: offer canceled: %w", ctx.Err())
	}

	local := s.pc.LocalDescription()
	if local == nil || local.SDP == "" {
		return "", errEmptyOffer
	}

	s.mu.Lock()
	s.offerSDP = local.SDP
	s.mu.Unlock()

	return local.SDP, nil
}

// OfferSDP returns the most recently created local offer.
func (s *Session) OfferSDP() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.offerSDP
}

// SetAnswer validates and normalizes the remote SDP answer against the local
// offer, then installs it on the peer connection.
func (s *Session) SetAnswer(answerSDP string) error {
	offer := s.OfferSDP()
	if offer == "" {
		return errOfferRequired
	}

	normalized, err := NormalizeAnswer(offer, answerSDP)
	if err != nil {
		return err
	}

	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  normalized,
	}); err != nil {
		return fmt.Errorf("webrtc: set remote answer: %w", err)
	}

	return nil
}

// SendDataChannel writes a text message once the data channel is open.
func (s *Session) SendDataChannel(ctx context.Context, message string) error {
	select {
	case <-s.dcOpen:
	case <-ctx.Done():
		return fmt.Errorf("webrtc: data channel send canceled: %w", ctx.Err())
	}

	if s.dc == nil {
		return errDataChannelMissing
	}

	if err := s.dc.SendText(message); err != nil {
		return fmt.Errorf("webrtc: send data channel message: %w", err)
	}

	return nil
}

// SendPTZ sends pan and tilt adjustments over the live-view data channel.
func (s *Session) SendPTZ(ctx context.Context, panDelta, tiltDelta int) error {
	for _, item := range []struct {
		instance string
		delta    int
	}{
		{"Camera.Pan", panDelta},
		{"Camera.Tilt", tiltDelta},
	} {
		if item.delta == 0 {
			continue
		}

		payload, err := BuildPTZDirective(item.instance, item.delta)
		if err != nil {
			return fmt.Errorf("webrtc: encode PTZ directive: %w", err)
		}

		if err := s.SendDataChannel(ctx, string(payload)); err != nil {
			return err
		}

		s.mu.Lock()
		s.stats.PTZDirectivesSent++
		s.mu.Unlock()
	}

	return nil
}

// Stats returns a snapshot of privacy-preserving media/session counters.
func (s *Session) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.stats
}

// Close releases the peer connection and data channel independently.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	s.closed = true
	s.mu.Unlock()

	if s.dc != nil {
		_ = s.dc.Close()
	}

	closeErr := s.pc.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("webrtc: close peer connection: %w", closeErr)
	}
	err := closeErr
	s.mu.Lock()
	s.closeErr = err
	s.stats.DataChannelState = "closed"
	s.stats.PeerConnectionState = s.pc.ConnectionState().String()
	s.mu.Unlock()

	return err
}
