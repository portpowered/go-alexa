package alexaapimodels

import "encoding/json"

// AVS event and live-view request/response models. The client uses these
// caller-facing projections; provider wire fields are generated separately
// from api/avs.yaml.

// SendEventRequest is an AVS event submitted over POST /v20160207/events.
//
//modelinventory:client-input SendEventRequest: event namespace, name, header metadata, and payload posted by Session.SendEvent.
type SendEventRequest struct {
	Namespace        string `json:"namespace"`
	Name             string `json:"name"`
	MessageID        string `json:"messageId,omitempty"`
	PayloadVersion   string `json:"payloadVersion,omitempty"`
	CorrelationToken string `json:"correlationToken,omitempty"`
	Payload          any    `json:"payload"`
}

// DirectiveHeader identifies one AVS directive.
//
//modelinventory:semantic DirectiveHeader: normalized directive header with correlation metadata.
type DirectiveHeader struct {
	Namespace        string `json:"namespace"`
	Name             string `json:"name"`
	MessageID        string `json:"messageId,omitempty"`
	PayloadVersion   string `json:"payloadVersion,omitempty"`
	CorrelationToken string `json:"correlationToken,omitempty"`
}

// Directive is a normalized AVS directive with its raw payload retained.
//
//modelinventory:semantic Directive: normalized directive envelope carrying raw JSON payload bytes.
type Directive struct {
	Header  DirectiveHeader `json:"header"`
	Payload json.RawMessage `json:"payload"`
}

// SendEventResponse reports the HTTP status and any synchronous directives.
//
//modelinventory:semantic SendEventResponse: accepted event status and synchronous directives returned by the event POST.
type SendEventResponse struct {
	StatusCode int         `json:"statusCode"`
	Directives []Directive `json:"directives,omitempty"`
}

// ViewerCapabilities is the capability document published for this viewer device.
//
//modelinventory:client-input ViewerCapabilities: viewer AVS capability document sent to the capability store.
type ViewerCapabilities struct {
	EnvelopeVersion string             `json:"envelopeVersion"`
	LegacyFlags     any                `json:"legacyFlags"`
	Capabilities    []ViewerCapability `json:"capabilities"`
}

// ViewerCapability describes one published AVS interface.
//
//modelinventory:client-input ViewerCapability: one AVS interface and optional configuration in a viewer capability document.
type ViewerCapability struct {
	Type           string `json:"type"`
	Interface      string `json:"interface"`
	Version        string `json:"version"`
	Configurations any    `json:"configurations,omitempty"`
}

// LiveViewStartRequest requests a camera live-view session.
//
//modelinventory:client-input LiveViewStartRequest: request target list, session type, and timing for RequestStartLiveView.
type LiveViewStartRequest struct {
	SessionType            string   `json:"sessionType"`
	RequestID              string   `json:"requestId,omitempty"`
	Targets                []string `json:"targets"`
	DeviceRequestStartTime string   `json:"deviceRequestStartTime,omitempty"`
	SelectionCriteria      string   `json:"selectionCriteria,omitempty"`
}

// LiveViewSessionPayload identifies a live-view session in start/stop events.
//
//modelinventory:client-input LiveViewSessionPayload: live-view session identifier sent in LiveViewStarted, LiveViewStopped, and stop events.
type LiveViewSessionPayload struct {
	SessionID string `json:"sessionId"`
}

// StartLiveViewDirective is the cloud response that opens a live-view session.
//
//modelinventory:semantic StartLiveViewDirective: cloud live-view session identity and assigned role.
type StartLiveViewDirective struct {
	SessionID   string `json:"sessionId"`
	SessionType string `json:"sessionType,omitempty"`
	RequestID   string `json:"requestId,omitempty"`
	Role        string `json:"role,omitempty"`
}

// LiveViewFailedDirective reports a rejected live-view request or camera failure.
//
//modelinventory:semantic LiveViewFailedDirective: normalized live-view failure code and message.
type LiveViewFailedDirective struct {
	RequestID string `json:"requestId,omitempty"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
}

// RTCICEServer is one STUN/TURN server from an RTCSessionController directive.
//
//modelinventory:semantic RTCICEServer: ICE server URL and optional credentials mapped from RTCSC initiation.
type RTCICEServer struct {
	URL        string `json:"url"`
	Username   string `json:"username,omitempty"`
	Credential string `json:"credential,omitempty"`
}

// RTCMediaStream describes one negotiated audio or video direction.
//
//modelinventory:semantic RTCMediaStream: audio or video stream direction from an RTCSC session directive.
type RTCMediaStream struct {
	Direction string `json:"direction"`
}

// RTCDataChannel names one negotiated data channel label.
//
//modelinventory:semantic RTCDataChannel: data-channel label from an RTCSC media stream declaration.
type RTCDataChannel struct {
	Label string `json:"label"`
}

// RTCMediaStreams groups negotiated audio, video, and data streams.
//
//modelinventory:semantic RTCMediaStreams: bundle policy and audio/video/data stream declarations from RTCSC.
type RTCMediaStreams struct {
	BundlePolicy string           `json:"bundlePolicy,omitempty"`
	Audio        RTCMediaStream   `json:"audio"`
	Video        RTCMediaStream   `json:"video"`
	Data         []RTCDataChannel `json:"data"`
}

// RTCSessionInitiate is the RTCSC session setup supplied by the cloud.
//
//modelinventory:semantic RTCSessionInitiate: normalized RTCSC InitiateSession payload passed to the WebRTC layer.
type RTCSessionInitiate struct {
	SessionID     string          `json:"sessionId"`
	SessionDomain string          `json:"sessionDomain,omitempty"`
	KeyExchange   string          `json:"keyExchange"`
	TrickleICE    bool            `json:"trickleICE"` //nolint:tagliatelle // Provider wire key is camel-cased trickleICE.
	ICEServers    []RTCICEServer  `json:"iceServers"`
	MediaStreams  RTCMediaStreams `json:"mediaStreams"`
}

// RTCSessionDescription carries an SDP offer or answer.
//
//modelinventory:semantic RTCSessionDescription: normalized SDP description with format and value.
type RTCSessionDescription struct {
	Format string `json:"format"`
	Value  string `json:"value"`
}

// OfferGeneratedForSessionRequest is sent to RTCSC with a locally gathered offer.
//
//modelinventory:client-input OfferGeneratedForSessionRequest: RTCSC session identity and SDP offer generated by the viewer.
type OfferGeneratedForSessionRequest struct {
	SessionID     string                `json:"sessionId"`
	SessionDomain string                `json:"sessionDomain,omitempty"`
	Offer         RTCSessionDescription `json:"offer"`
}

// PeerConnectionDirective carries an RTCSC answer or update description.
//
//modelinventory:semantic PeerConnectionDirective: normalized RTCSC peer-connection session and optional SDP descriptions.
type PeerConnectionDirective struct {
	SessionID     string                 `json:"sessionId"`
	SessionDomain string                 `json:"sessionDomain,omitempty"`
	IsProvisional bool                   `json:"isProvisional,omitempty"`
	Answer        *RTCSessionDescription `json:"answer,omitempty"`
	Offer         *RTCSessionDescription `json:"offer,omitempty"`
}

// AnswerValue returns the answer SDP value or an empty string.
func (d *PeerConnectionDirective) AnswerValue() string {
	if d == nil || d.Answer == nil {
		return ""
	}

	return d.Answer.Value
}

// FirstFrameRenderedRequest reports the first rendered camera frame.
//
//modelinventory:client-input FirstFrameRenderedRequest: live-view session ID and latency metadata reported after first frame.
type FirstFrameRenderedRequest struct {
	SessionID                 string `json:"sessionId"`
	AlexaLatencyMetadata      any    `json:"alexaLatencyMetadata,omitempty"`
	FirstFrameLatencyMetadata any    `json:"firstFrameLatencyMetadata,omitempty"`
}

// PTZAdjustRangePayload is the data-channel PTZ range delta payload.
//
//modelinventory:client-input PTZAdjustRangePayload: pan or tilt delta sent over the live-view data channel.
type PTZAdjustRangePayload struct {
	RangeValueDelta        int  `json:"rangeValueDelta"`
	RangeValueDeltaDefault bool `json:"rangeValueDeltaDefault"`
}

// PTZDirectiveHeader identifies a data-channel Camera Pan/Tilt directive.
//
//modelinventory:client-input PTZDirectiveHeader: data-channel PTZ directive header with instance and correlation metadata.
type PTZDirectiveHeader struct {
	Namespace        string `json:"namespace"`
	Name             string `json:"name"`
	MessageID        string `json:"messageId"`
	Instance         string `json:"instance"`
	PayloadVersion   string `json:"payloadVersion"`
	CorrelationToken string `json:"correlationToken"`
}

// PTZDirective is the data-channel PTZ directive envelope.
//
//modelinventory:client-input PTZDirective: data-channel PTZ directive header and range delta payload.
type PTZDirective struct {
	Header  PTZDirectiveHeader    `json:"header"`
	Payload PTZAdjustRangePayload `json:"payload"`
}

// PTZDirectiveContainer wraps a data-channel PTZ directive.
//
//modelinventory:client-input PTZDirectiveContainer: JSON envelope sent on the live-view data channel for PTZ input.
type PTZDirectiveContainer struct {
	Directive PTZDirective `json:"directive"`
}
