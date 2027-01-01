package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pion/webrtc/v4"
)

const (
	liveViewNamespace     = "Alexa.Camera.LiveViewController"
	rtcSessionNamespace   = "Alexa.RTCSessionController"
	liveViewPayloadVer    = "2.2"
	rtcSessionPayloadVer  = "3.1"
	maxLiveViewDuration   = 15 * time.Minute
	defaultLiveViewDur    = 20 * time.Second
	liveViewStopGrace     = 4 * time.Second
	liveViewICEGatherWait = 6 * time.Second
)

type startLiveViewDirectivePayload struct {
	SessionID   string `json:"sessionId"`
	SessionType string `json:"sessionType"`
	RequestID   string `json:"requestId"`
	Role        string `json:"role"`
}

type initiateSessionDirectivePayload struct {
	SessionID     string `json:"sessionId"`
	SessionDomain string `json:"sessionDomain"`
	KeyExchange   string `json:"keyExchange"`
	TrickleICE    bool   `json:"trickleICE"`
	IceServers    []struct {
		URL        string `json:"url"`
		Username   string `json:"username"`
		Credential string `json:"credential"`
	} `json:"iceServers"`
	MediaStreams struct {
		BundlePolicy string `json:"bundlePolicy"`
		Audio        struct {
			Direction string `json:"direction"`
		} `json:"audio"`
		Video struct {
			Direction string `json:"direction"`
		} `json:"video"`
		Data []struct {
			Label string `json:"label"`
		} `json:"data"`
	} `json:"mediaStreams"`
}

type peerConnectionDirectivePayload struct {
	SessionID     string `json:"sessionId"`
	SessionDomain string `json:"sessionDomain"`
	IsProvisional bool   `json:"isProvisional"`
	Answer        struct {
		Format string `json:"format"`
		Value  string `json:"value"`
	} `json:"answer"`
	Offer struct {
		Format string `json:"format"`
		Value  string `json:"value"`
	} `json:"offer"`
}

type liveViewSummary struct {
	EndpointID          string `json:"endpointId"`
	RequestID           string `json:"requestId"`
	SessionIDPresent    bool   `json:"sessionIdPresent"`
	RemoteAnswerApplied bool   `json:"remoteAnswerApplied"`
	Connected           bool   `json:"connected"`
	FirstVideoRTP       bool   `json:"firstVideoRtp"`
	FirstVideoRTPMs     int64  `json:"firstVideoRtpMs,omitempty"`
	FirstAudioRTP       bool   `json:"firstAudioRtp"`
	FirstAudioRTPMs     int64  `json:"firstAudioRtpMs,omitempty"`
	VideoCodec          string `json:"videoCodec,omitempty"`
	AudioCodec          string `json:"audioCodec,omitempty"`
	VideoPackets        int    `json:"videoPackets"`
	AudioPackets        int    `json:"audioPackets"`
	DataChannelOpened   bool   `json:"dataChannelOpened"`
	DataChannelState    string `json:"dataChannelState,omitempty"`
	DataChannelLabel    string `json:"dataChannelLabel,omitempty"`
	DataChannelMessages int    `json:"dataChannelMessages"`
	DataChannelLastKind string `json:"dataChannelLastKind,omitempty"`
	PTZDirectivesSent   int    `json:"ptzDirectivesSent"`
	PeerConnectionState string `json:"peerConnectionState,omitempty"`
	StopRequested       bool   `json:"stopRequested"`
	LiveViewStoppedSent bool   `json:"liveViewStoppedSent"`
}

type liveViewSession struct {
	client           *avsEventClient
	endpointID       string
	requestID        string
	started          time.Time
	mu               sync.Mutex
	summary          liveViewSummary
	pc               *webrtc.PeerConnection
	dc               *webrtc.DataChannel
	dcOpen           chan struct{}
	dcOpenClosed     bool
	sessionID        string
	sessionDomain    string
	correlationToken string
	stopRequested    bool
	stopped          bool
	liveStarted      bool
	liveStopped      bool
	failure          error
}

func newLiveViewSession(client *avsEventClient, endpointID string) *liveViewSession {
	requestID := uuid.NewString()

	return &liveViewSession{
		client:     client,
		endpointID: endpointID,
		requestID:  requestID,
		started:    time.Now(),
		dcOpen:     make(chan struct{}),
		summary: liveViewSummary{
			EndpointID: endpointID,
			RequestID:  requestID,
		},
	}
}

func (s *liveViewSession) setFailure(err error) {
	s.mu.Lock()
	if s.failure == nil {
		s.failure = err
	}
	s.mu.Unlock()
}

func (s *liveViewSession) sendEvent(ctx context.Context, namespace, name, payloadVersion, correlationToken string, payload any) error {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()

	directives, _, err := client.SendEvent(ctx, namespace, name, payloadVersion, correlationToken, payload)
	if err != nil {
		return err
	}

	client.enqueue(ctx, directives)

	return nil
}

func (s *liveViewSession) startRequest(ctx context.Context) error {
	s.mu.Lock()
	requestID := s.requestID
	s.mu.Unlock()

	return s.sendEvent(ctx, liveViewNamespace, "RequestStartLiveView", liveViewPayloadVer, "", map[string]any{
		"sessionType":            "SINGLEVIEW",
		"requestId":              requestID,
		"targets":                []string{s.endpointID},
		"deviceRequestStartTime": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	})
}

func (s *liveViewSession) onStartLiveView(ctx context.Context, directive avsDirective) {
	var payload startLiveViewDirectivePayload
	if err := json.Unmarshal(directive.Payload, &payload); err != nil {
		s.setFailure(fmt.Errorf("decode StartLiveView directive: %w", err))
		return
	}

	if payload.SessionID == "" {
		s.setFailure(errors.New("StartLiveView directive carried no sessionId"))
		return
	}

	s.mu.Lock()
	s.sessionID = payload.SessionID
	if directive.Header.CorrelationToken != "" {
		s.correlationToken = directive.Header.CorrelationToken
	}
	s.summary.SessionIDPresent = true
	s.liveStarted = true
	s.mu.Unlock()

	if err := s.sendEvent(ctx, liveViewNamespace, "LiveViewStarted", liveViewPayloadVer, "", map[string]any{
		"sessionId": payload.SessionID,
	}); err != nil {
		s.setFailure(err)
	}
}

func (s *liveViewSession) onInitiateSession(ctx context.Context, directive avsDirective) {
	if directive.Header.CorrelationToken == "" {
		s.setFailure(errors.New("InitiateSession directive carried no correlationToken"))
		return
	}

	var payload initiateSessionDirectivePayload
	if err := json.Unmarshal(directive.Payload, &payload); err != nil {
		s.setFailure(fmt.Errorf("decode InitiateSession directive: %w", err))
		return
	}

	if payload.SessionID == "" {
		s.setFailure(errors.New("InitiateSession directive carried no sessionId"))
		return
	}

	s.mu.Lock()
	if s.pc != nil {
		s.mu.Unlock()
		return
	}

	s.sessionID = payload.SessionID
	s.sessionDomain = payload.SessionDomain
	s.correlationToken = directive.Header.CorrelationToken
	s.summary.SessionIDPresent = true
	s.mu.Unlock()

	iceServers := make([]webrtc.ICEServer, 0, len(payload.IceServers))
	for _, server := range payload.IceServers {
		iceServer := webrtc.ICEServer{URLs: []string{server.URL}}
		if server.Username != "" {
			iceServer.Username = server.Username
			iceServer.Credential = server.Credential
		}

		iceServers = append(iceServers, iceServer)
	}

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{
		ICEServers:    iceServers,
		BundlePolicy:  webrtc.BundlePolicyMaxBundle,
		RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire,
	})
	if err != nil {
		s.setFailure(fmt.Errorf("create WebRTC peer connection: %w", err))
		return
	}

	s.mu.Lock()
	s.pc = pc
	s.summary.PeerConnectionState = pc.ConnectionState().String()
	s.mu.Unlock()

	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		s.mu.Lock()
		s.summary.PeerConnectionState = "ice:" + state.String()
		s.mu.Unlock()
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		s.mu.Lock()
		s.summary.PeerConnectionState = state.String()
		if state == webrtc.PeerConnectionStateConnected {
			s.summary.Connected = true
		}
		s.mu.Unlock()
	})

	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		mimeType := track.Codec().MimeType
		kind := track.Kind()

		s.mu.Lock()
		if kind == webrtc.RTPCodecTypeVideo {
			s.summary.VideoCodec = mimeType
		} else {
			s.summary.AudioCodec = mimeType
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
					s.summary.VideoPackets++
					if !s.summary.FirstVideoRTP {
						s.summary.FirstVideoRTP = true
						s.summary.FirstVideoRTPMs = time.Since(s.started).Milliseconds()
					}
				} else {
					s.summary.AudioPackets++
					if !s.summary.FirstAudioRTP {
						s.summary.FirstAudioRTP = true
						s.summary.FirstAudioRTPMs = time.Since(s.started).Milliseconds()
					}
				}
				s.mu.Unlock()
			}
		}()
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		s.attachDataChannel(dc)
	})

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		s.setFailure(fmt.Errorf("add audio transceiver: %w", err))
		return
	}

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		s.setFailure(fmt.Errorf("add video transceiver: %w", err))
		return
	}

	dataChannelLabel := "live-view-data-channel"
	if len(payload.MediaStreams.Data) > 0 && payload.MediaStreams.Data[0].Label != "" {
		dataChannelLabel = payload.MediaStreams.Data[0].Label
	}

	dc, err := pc.CreateDataChannel(dataChannelLabel, nil)
	if err != nil {
		s.setFailure(fmt.Errorf("create live-view data channel: %w", err))
		return
	}

	s.mu.Lock()
	s.dc = dc
	s.summary.DataChannelLabel = dataChannelLabel
	s.mu.Unlock()
	s.attachDataChannel(dc)

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		s.setFailure(fmt.Errorf("create WebRTC offer: %w", err))
		return
	}

	if err := pc.SetLocalDescription(offer); err != nil {
		s.setFailure(fmt.Errorf("set WebRTC local description: %w", err))
		return
	}

	gatherTimer := time.NewTimer(liveViewICEGatherWait)
	defer gatherTimer.Stop()

	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-gatherTimer.C:
	case <-ctx.Done():
		return
	}

	localDescription := pc.LocalDescription()
	if localDescription == nil || localDescription.SDP == "" {
		s.setFailure(errors.New("WebRTC offer was empty after ICE gathering"))
		return
	}

	if err := s.sendEvent(ctx, rtcSessionNamespace, "OfferGeneratedForSession", rtcSessionPayloadVer, directive.Header.CorrelationToken, map[string]any{
		"sessionId":     s.sessionID,
		"sessionDomain": s.sessionDomain,
		"offer": map[string]any{
			"format": "SDP",
			"value":  localDescription.SDP,
		},
	}); err != nil {
		s.setFailure(err)
	}
}

func (s *liveViewSession) attachDataChannel(dc *webrtc.DataChannel) {
	label := dc.Label()
	dc.OnOpen(func() {
		s.mu.Lock()
		s.summary.DataChannelOpened = true
		s.summary.DataChannelState = "open"
		if s.summary.DataChannelLabel == "" {
			s.summary.DataChannelLabel = label
		}
		if !s.dcOpenClosed {
			s.dcOpenClosed = true
			close(s.dcOpen)
		}
		s.mu.Unlock()
	})
	dc.OnClose(func() {
		s.mu.Lock()
		s.summary.DataChannelState = "closed"
		s.mu.Unlock()
	})
	dc.OnError(func(err error) {
		s.mu.Lock()
		if s.stopRequested {
			s.summary.DataChannelState = "closed"
		} else {
			s.summary.DataChannelState = "error"
		}
		s.mu.Unlock()
	})
	dc.OnMessage(func(message webrtc.DataChannelMessage) {
		kind := summarizeDataChannelMessage(message.Data)
		s.mu.Lock()
		s.summary.DataChannelMessages++
		s.summary.DataChannelLastKind = kind
		s.mu.Unlock()
	})
}

func summarizeDataChannelMessage(data []byte) string {
	var envelope struct {
		Directive *struct {
			Header *struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"header"`
		} `json:"directive"`
		Header *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"header"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(data, &envelope); err == nil {
		switch {
		case envelope.Directive != nil && envelope.Directive.Header != nil && envelope.Directive.Header.Name != "":
			return envelope.Directive.Header.Namespace + "/" + envelope.Directive.Header.Name
		case envelope.Header != nil && envelope.Header.Name != "":
			return envelope.Header.Namespace + "/" + envelope.Header.Name
		case envelope.Name != "":
			return envelope.Namespace + "/" + envelope.Name
		}
	}
	return fmt.Sprintf("bytes:%d", len(data))
}

type ptzAdjustRangePayload struct {
	RangeValueDelta        int  `json:"rangeValueDelta"`
	RangeValueDeltaDefault bool `json:"rangeValueDeltaDefault"`
}

func buildPTZDirectivePayload(instance string, delta int) map[string]any {
	return map[string]any{
		"directive": map[string]any{
			"header": map[string]any{
				"namespace":        "Alexa.RangeController",
				"name":             "AdjustRangeValue",
				"messageId":        uuid.NewString(),
				"instance":         instance,
				"payloadVersion":   "3",
				"correlationToken": uuid.NewString(),
			},
			"payload": ptzAdjustRangePayload{RangeValueDelta: delta, RangeValueDeltaDefault: false},
		},
	}
}

func (s *liveViewSession) sendPTZ(ctx context.Context, panDelta, tiltDelta int) {
	if panDelta == 0 && tiltDelta == 0 {
		return
	}

	select {
	case <-s.dcOpen:
	case <-ctx.Done():
		return
	}

	// Give the peer a brief moment after the channel opens before sending input.
	select {
	case <-time.After(500 * time.Millisecond):
	case <-ctx.Done():
		return
	}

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

		payload, err := json.Marshal(buildPTZDirectivePayload(item.instance, item.delta))
		if err != nil {
			s.setFailure(fmt.Errorf("encode PTZ directive: %w", err))
			return
		}

		s.mu.Lock()
		dc := s.dc
		s.mu.Unlock()
		if dc == nil {
			return
		}

		if err := dc.SendText(string(payload)); err != nil {
			s.setFailure(fmt.Errorf("send PTZ directive (%s): %w", item.instance, err))
			return
		}

		s.mu.Lock()
		s.summary.PTZDirectivesSent++
		s.mu.Unlock()

		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
}

func (s *liveViewSession) onPeerConnectionDirective(directive avsDirective) {
	var payload peerConnectionDirectivePayload
	if err := json.Unmarshal(directive.Payload, &payload); err != nil {
		s.setFailure(fmt.Errorf("decode %s directive: %w", directive.Header.Name, err))
		return
	}

	answerSDP := payload.Answer.Value
	if answerSDP == "" {
		answerSDP = payload.Offer.Value
	}

	if answerSDP == "" {
		s.setFailure(fmt.Errorf("%s directive carried no SDP answer", directive.Header.Name))
		return
	}

	s.mu.Lock()
	pc := s.pc
	alreadyApplied := s.summary.RemoteAnswerApplied
	s.mu.Unlock()

	if pc == nil {
		s.setFailure(errors.New("received WebRTC answer before peer connection was created"))
		return
	}

	if alreadyApplied {
		return
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  answerSDP,
	}); err != nil {
		s.setFailure(fmt.Errorf("set WebRTC remote description: %w", err))
		return
	}

	s.mu.Lock()
	s.summary.RemoteAnswerApplied = true
	s.mu.Unlock()
}

func (s *liveViewSession) beginStop(ctx context.Context) {
	s.mu.Lock()
	if s.stopRequested {
		s.mu.Unlock()
		return
	}

	s.stopRequested = true
	s.summary.StopRequested = true
	if s.summary.DataChannelOpened {
		s.summary.DataChannelState = "closing"
	}
	sessionID := s.sessionID
	pc := s.pc
	s.mu.Unlock()

	if pc != nil {
		_ = pc.Close()
	}

	if sessionID == "" {
		return
	}

	if err := s.sendEvent(ctx, liveViewNamespace, "RequestStopLiveView", liveViewPayloadVer, "", map[string]any{
		"sessionId": sessionID,
	}); err != nil {
		s.setFailure(err)
	}
}

func (s *liveViewSession) sendLiveViewStopped(ctx context.Context) {
	s.mu.Lock()
	if s.liveStopped {
		s.mu.Unlock()
		return
	}

	sessionID := s.sessionID
	if sessionID == "" {
		s.mu.Unlock()
		return
	}

	s.liveStopped = true
	s.summary.LiveViewStoppedSent = true
	s.mu.Unlock()

	if err := s.sendEvent(ctx, liveViewNamespace, "LiveViewStopped", liveViewPayloadVer, "", map[string]any{
		"sessionId": sessionID,
	}); err != nil {
		s.setFailure(err)
	}
}

func (s *liveViewSession) handleDirective(ctx context.Context, directive avsDirective) bool {
	namespace := directive.Header.Namespace
	name := directive.Header.Name

	switch {
	case namespace == liveViewNamespace && name == "StartLiveView":
		s.onStartLiveView(ctx, directive)
		return true
	case namespace == liveViewNamespace && (name == "RequestStartLiveViewFailed" || name == "CameraConnectionFailed"):
		var payload struct {
			RequestID string `json:"requestId"`
			Error     struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(directive.Payload, &payload)
		code := payload.Error.Code
		if code == "" {
			code = payload.Code
		}
		message := payload.Error.Message
		if message == "" {
			message = payload.Message
		}
		s.setFailure(fmt.Errorf("%s: %s %s", name, code, message))
		return false
	case namespace == liveViewNamespace && name == "StopLiveView":
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		s.sendLiveViewStopped(ctx)
		return false
	case namespace == rtcSessionNamespace && name == "InitiateSession":
		s.onInitiateSession(ctx, directive)
		return true
	case namespace == rtcSessionNamespace && (name == "StartPeerConnection" || name == "UpdatePeerConnection" || name == "GenerateAnswerForSession"):
		s.onPeerConnectionDirective(directive)
		return true
	case namespace == rtcSessionNamespace && (name == "SessionDisconnected" || name == "DisconnectSession"):
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		return false
	default:
		return true
	}
}

func (s *liveViewSession) cleanup(ctx context.Context) {
	s.mu.Lock()
	pc := s.pc
	sessionID := s.sessionID
	liveStopped := s.liveStopped
	s.mu.Unlock()

	if pc != nil {
		_ = pc.Close()
	}

	if sessionID != "" && !liveStopped {
		s.sendLiveViewStopped(ctx)
	}
}

func (s *liveViewSession) snapshot() liveViewSummary {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.summary
}

func (s *liveViewSession) failureError() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.failure
}

func runLiveView(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("liveview", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "camera endpoint ID from cameras")
	duration := fs.Duration("duration", defaultLiveViewDur, "how long to keep the session open")
	panDelta := fs.Int("pan-delta", 0, "PTZ pan delta to send over the data channel once it opens (0 disables)")
	tiltDelta := fs.Int("tilt-delta", 0, "PTZ tilt delta to send over the data channel once it opens (0 disables)")
	confirmed := fs.Bool("yes", false, "confirm starting a real camera live-view session")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	if *duration <= 0 || *duration > maxLiveViewDuration {
		return fmt.Errorf("--duration must be between 0 and %s", maxLiveViewDuration)
	}

	stateDir := stateDirectory(*stateDirFlag)

	credentials, err := loadSavedCredentials(stateDir)
	if err != nil {
		return err
	}

	regionName := credentials.Region
	if regionName == "" {
		regionName = defaultHarnessRegion
	}

	region, err := parseRegion(regionName)
	if err != nil {
		return err
	}

	if credentials.AccessToken == "" {
		return errors.New("saved credentials have no access token; run refresh or login again")
	}

	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	_ = session.Close()
	if err != nil {
		return err
	}

	found := false
	for _, endpoint := range endpoints {
		if endpoint != nil && (endpoint.ID == *endpointID || endpoint.EndpointID == *endpointID) {
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if err := syncViewerCapabilities(ctx, region, credentials.AccessToken); err != nil {
		return fmt.Errorf("publish viewer capabilities: %w", err)
	}

	client := newAVSEventClient(credentials.AccessToken, eventAuthorityForRegion(string(region)))
	if err := client.Open(ctx); err != nil {
		client.Close()
		return err
	}
	defer client.Close()

	live := newLiveViewSession(client, *endpointID)
	if err := live.startRequest(ctx); err != nil {
		return err
	}

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()
	if *panDelta != 0 || *tiltDelta != 0 {
		go live.sendPTZ(sessionCtx, *panDelta, *tiltDelta)
	}

	durationTimer := time.NewTimer(*duration)
	defer durationTimer.Stop()

	var stopTimer *time.Timer
	var stopTimerC <-chan time.Time

	running := true
	for running {
		select {
		case <-ctx.Done():
			cancelSession()
			live.cleanup(context.Background())
			return ctx.Err()
		case streamErr := <-client.errs:
			cancelSession()
			live.cleanup(context.Background())
			return fmt.Errorf("directive stream failed: %w", streamErr)
		case directive := <-client.directives:
			if !live.handleDirective(ctx, directive) {
				running = false
			}
		case <-durationTimer.C:
			live.beginStop(ctx)
			stopTimer = time.NewTimer(liveViewStopGrace)
			stopTimerC = stopTimer.C
		case <-stopTimerC:
			running = false
		}
	}

	if stopTimer != nil {
		stopTimer.Stop()
	}

	cancelSession()
	live.cleanup(context.Background())
	summary := live.snapshot()
	if err := writeJSON(os.Stdout, summary); err != nil {
		return err
	}

	return live.failureError()
}
