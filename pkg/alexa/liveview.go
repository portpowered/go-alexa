package alexa

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

const (
	liveViewNamespace    = "Alexa.Camera.LiveViewController"
	rtcSessionNamespace  = "Alexa.RTCSessionController"
	liveViewPayloadVer   = alexamodels.ViewerCapabilityVersionV22
	rtcSessionPayloadVer = alexamodels.ViewerCapabilityVersionV31
	liveViewTimeLayout   = "2006-01-02T15:04:05.000Z"
)

// LiveViewSession owns one live-view event stream and the signaling state for
// one camera session. It is created from an account Session, never stored on
// the reusable Client.
type LiveViewSession struct {
	stream *EventStream

	mu               sync.Mutex
	request          alexaapimodels.LiveViewStartRequest
	sessionID        string
	sessionDomain    string
	correlationToken string
	start            *alexaapimodels.StartLiveViewDirective
	initiate         *alexaapimodels.RTCSessionInitiate
	peerConnection   *alexaapimodels.PeerConnectionDirective
	failure          *alexaapimodels.LiveViewFailedDirective
	stopped          bool
}

// NewLiveViewSession opens an independent event stream and submits
// RequestStartLiveView for the camera target. The returned sessional object
// owns that stream; closing it does not close the Session or other streams.
func (s *Session) NewLiveViewSession(
	ctx context.Context,
	req alexaapimodels.LiveViewStartRequest,
) (*LiveViewSession, error) {
	if len(req.Targets) == 0 || strings.TrimSpace(req.Targets[0]) == "" {
		return nil, &alexaapimodels.BadRequestError{Message: "at least one live-view target is required", Err: nil}
	}

	if req.SessionType == "" {
		req.SessionType = "SINGLEVIEW"
	}

	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}

	if req.DeviceRequestStartTime == "" {
		req.DeviceRequestStartTime = time.Now().UTC().Format(liveViewTimeLayout)
	}

	stream, err := s.OpenEventStream(ctx)
	if err != nil {
		return nil, err
	}

	live := &LiveViewSession{stream: stream, request: req}
	_, err = stream.SendEvent(ctx, alexaapimodels.SendEventRequest{
		Namespace:      liveViewNamespace,
		Name:           "RequestStartLiveView",
		PayloadVersion: liveViewPayloadVer,
		Payload:        req,
	})
	if err != nil {
		_ = stream.Close()

		return nil, err
	}

	return live, nil
}

// NextDirective returns the next directive for this live-view session.
func (l *LiveViewSession) NextDirective(ctx context.Context) (*alexaapimodels.Directive, error) {
	return l.stream.NextDirective(ctx)
}

// ProcessDirective updates live-view state and sends required acknowledgments.
//
//nolint:cyclop // Directive dispatch covers each LiveViewController and RTCSC event.
func (l *LiveViewSession) ProcessDirective(ctx context.Context, directive alexaapimodels.Directive) error {
	namespace := directive.Header.Namespace
	name := directive.Header.Name

	switch {
	case namespace == liveViewNamespace && name == "StartLiveView":
		start, err := ParseStartLiveViewDirective(directive)
		if err != nil {
			return err
		}

		l.mu.Lock()
		l.start = start
		l.sessionID = start.SessionID
		if directive.Header.CorrelationToken != "" {
			l.correlationToken = directive.Header.CorrelationToken
		}
		l.mu.Unlock()

		if start.SessionID != "" {
			return l.sendLiveViewEvent(ctx, "LiveViewStarted", alexaapimodels.LiveViewSessionPayload{SessionID: start.SessionID})
		}

		return nil
	case namespace == liveViewNamespace && (name == "RequestStartLiveViewFailed" || name == "CameraConnectionFailed"):
		failure, err := ParseLiveViewFailedDirective(directive)
		if err != nil {
			return err
		}

		l.mu.Lock()
		l.failure = failure
		l.mu.Unlock()

		return nil
	case namespace == liveViewNamespace && name == "StopLiveView":
		l.mu.Lock()
		l.stopped = true
		l.mu.Unlock()

		return l.sendLiveViewStopped(ctx)
	case namespace == rtcSessionNamespace && name == "InitiateSession":
		initiate, err := ParseRTCSessionInitiate(directive)
		if err != nil {
			return err
		}

		l.mu.Lock()
		l.initiate = initiate
		l.sessionID = initiate.SessionID
		l.sessionDomain = initiate.SessionDomain
		l.correlationToken = directive.Header.CorrelationToken
		l.mu.Unlock()

		return nil
	case namespace == rtcSessionNamespace && name == "StartPeerConnection":
		peer, err := ParsePeerConnectionDirective(directive)
		if err != nil {
			return err
		}

		l.mu.Lock()
		l.peerConnection = peer
		l.sessionID = peer.SessionID
		l.sessionDomain = peer.SessionDomain
		l.mu.Unlock()

		return nil
	case namespace == rtcSessionNamespace && (name == "SessionDisconnected" || name == "DisconnectSession"):
		l.mu.Lock()
		l.stopped = true
		l.mu.Unlock()

		return nil
	default:
		return nil
	}
}

func (l *LiveViewSession) sendLiveViewEvent(
	ctx context.Context,
	name string,
	payload any,
) error {
	return l.sendEvent(ctx, liveViewNamespace, name, liveViewPayloadVer, "", payload)
}

func (l *LiveViewSession) sendEvent(
	ctx context.Context,
	namespace string,
	name string,
	payloadVersion string,
	correlationToken string,
	payload any,
) error {
	_, err := l.stream.SendEvent(ctx, alexaapimodels.SendEventRequest{
		Namespace:        namespace,
		Name:             name,
		PayloadVersion:   payloadVersion,
		CorrelationToken: correlationToken,
		Payload:          payload,
	})

	return err
}

// SendOffer sends an RTCSC OfferGeneratedForSession event with the directive
// correlation token retained from InitiateSession.
func (l *LiveViewSession) SendOffer(ctx context.Context, offer alexaapimodels.RTCSessionDescription) error {
	l.mu.Lock()
	sessionID := l.sessionID
	sessionDomain := l.sessionDomain
	correlationToken := l.correlationToken
	l.mu.Unlock()

	if sessionID == "" || correlationToken == "" {
		return &alexaapimodels.BadRequestError{Message: "no active RTCSC session for an offer", Err: nil}
	}

	return l.sendEvent(ctx, rtcSessionNamespace, "OfferGeneratedForSession", rtcSessionPayloadVer, correlationToken,
		alexaapimodels.OfferGeneratedForSessionRequest{
			SessionID:     sessionID,
			SessionDomain: sessionDomain,
			Offer:         offer,
		})
}

// SendFirstFrameRendered reports first-frame latency metadata to the cloud.
func (l *LiveViewSession) SendFirstFrameRendered(
	ctx context.Context,
	req alexaapimodels.FirstFrameRenderedRequest,
) error {
	if req.SessionID == "" {
		l.mu.Lock()
		req.SessionID = l.sessionID
		l.mu.Unlock()
	}

	return l.sendLiveViewEvent(ctx, "FirstFrameRendered", req)
}

// RequestStop sends RequestStopLiveView for the active session.
func (l *LiveViewSession) RequestStop(ctx context.Context) error {
	l.mu.Lock()
	sessionID := l.sessionID
	l.mu.Unlock()

	if sessionID == "" {
		return &alexaapimodels.BadRequestError{Message: "no active live-view session to stop", Err: nil}
	}

	return l.sendLiveViewEvent(ctx, "RequestStopLiveView", alexaapimodels.LiveViewSessionPayload{SessionID: sessionID})
}

func (l *LiveViewSession) sendLiveViewStopped(ctx context.Context) error {
	l.mu.Lock()
	sessionID := l.sessionID
	l.mu.Unlock()

	if sessionID == "" {
		return nil
	}

	return l.sendLiveViewEvent(ctx, "LiveViewStopped", alexaapimodels.LiveViewSessionPayload{SessionID: sessionID})
}

// SessionID returns the active cloud session ID.
func (l *LiveViewSession) SessionID() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.sessionID
}

// StartDirective returns the last StartLiveView directive.
func (l *LiveViewSession) StartDirective() *alexaapimodels.StartLiveViewDirective {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.start
}

// RTCSessionInitiate returns the last InitiateSession payload.
func (l *LiveViewSession) RTCSessionInitiate() *alexaapimodels.RTCSessionInitiate {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.initiate
}

// PeerConnection returns the last RTCSC peer-connection directive.
func (l *LiveViewSession) PeerConnection() *alexaapimodels.PeerConnectionDirective {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.peerConnection
}

// Failure returns the last live-view failure directive, if any.
func (l *LiveViewSession) Failure() *alexaapimodels.LiveViewFailedDirective {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.failure
}

// Close closes the live-view session's event stream independently.
func (l *LiveViewSession) Close() error {
	return l.stream.Close()
}
