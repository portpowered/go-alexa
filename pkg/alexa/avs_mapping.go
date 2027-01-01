package alexa

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

func normalizeSendEventRequest(req alexaapimodels.SendEventRequest) (alexaapimodels.SendEventRequest, error) {
	if req.Namespace == "" || req.Name == "" {
		return alexaapimodels.SendEventRequest{}, &alexaapimodels.BadRequestError{
			Message: "event namespace and name are required",
			Err:     nil,
		}
	}

	normalized := req
	if normalized.MessageID == "" {
		normalized.MessageID = uuid.NewString()
	}

	if normalized.Payload == nil {
		normalized.Payload = struct{}{}
	}

	return normalized, nil
}

func sendEventRequestToWire(req alexaapimodels.SendEventRequest) (alexamodels.AVSEventEnvelope, error) {
	payload, err := json.Marshal(req.Payload)
	if err != nil {
		return alexamodels.AVSEventEnvelope{}, &alexaapimodels.BadRequestError{
			Message: "encode event payload",
			Err:     err,
		}
	}

	return alexamodels.AVSEventEnvelope{
		Event: alexamodels.AVSEvent{
			Header: alexamodels.AVSEventHeader{
				Namespace:        req.Namespace,
				Name:             req.Name,
				MessageId:        req.MessageID,
				PayloadVersion:   req.PayloadVersion,
				CorrelationToken: req.CorrelationToken,
			},
			Payload: payload,
		},
	}, nil
}

func wireDirectiveToPublic(directive alexamodels.AVSDirective) alexaapimodels.Directive {
	return alexaapimodels.Directive{
		Header: alexaapimodels.DirectiveHeader{
			Namespace:        directive.Header.Namespace,
			Name:             directive.Header.Name,
			MessageID:        directive.Header.MessageId,
			PayloadVersion:   directive.Header.PayloadVersion,
			CorrelationToken: directive.Header.CorrelationToken,
		},
		Payload: append(json.RawMessage(nil), directive.Payload...),
	}
}

func directivePayload[T any](directive alexaapimodels.Directive) (*T, error) {
	if len(bytes.TrimSpace(directive.Payload)) == 0 {
		return nil, &alexaapimodels.BadRequestError{
			Message: fmt.Sprintf("%s/%s directive carried no payload", directive.Header.Namespace, directive.Header.Name),
			Err:     nil,
		}
	}

	var payload T

	err := json.Unmarshal(directive.Payload, &payload)
	if err != nil {
		return nil, &alexaapimodels.SdkError{
			Message: fmt.Sprintf("decode %s/%s directive payload", directive.Header.Namespace, directive.Header.Name),
			Err:     err,
		}
	}

	return &payload, nil
}

// ParseStartLiveViewDirective decodes a StartLiveView directive payload.
func ParseStartLiveViewDirective(directive alexaapimodels.Directive) (*alexaapimodels.StartLiveViewDirective, error) {
	payload, err := directivePayload[alexamodels.StartLiveViewPayload](directive)
	if err != nil {
		return nil, err
	}

	return &alexaapimodels.StartLiveViewDirective{
		SessionID:   payload.SessionId,
		SessionType: payload.SessionType,
		RequestID:   payload.RequestId,
		Role:        payload.Role,
	}, nil
}

// ParseLiveViewFailedDirective decodes a live-view failure directive payload.
func ParseLiveViewFailedDirective(directive alexaapimodels.Directive) (*alexaapimodels.LiveViewFailedDirective, error) {
	payload, err := directivePayload[alexamodels.RequestStartLiveViewFailedPayload](directive)
	if err != nil {
		return nil, err
	}

	code := payload.Code
	message := payload.Message
	if payload.Error != nil {
		if payload.Error.Code != "" {
			code = payload.Error.Code
		}

		if payload.Error.Message != "" {
			message = payload.Error.Message
		}
	}

	return &alexaapimodels.LiveViewFailedDirective{
		RequestID: payload.RequestId,
		Code:      code,
		Message:   message,
	}, nil
}

// ParseRTCSessionInitiate decodes an RTCSessionController/InitiateSession payload.
func ParseRTCSessionInitiate(directive alexaapimodels.Directive) (*alexaapimodels.RTCSessionInitiate, error) {
	payload, err := directivePayload[alexamodels.RTCSessionInitiatePayload](directive)
	if err != nil {
		return nil, err
	}

	iceServers := make([]alexaapimodels.RTCICEServer, 0, len(payload.IceServers))
	for _, server := range payload.IceServers {
		iceServers = append(iceServers, alexaapimodels.RTCICEServer{
			URL:        server.Url,
			Username:   server.Username,
			Credential: server.Credential,
		})
	}

	data := make([]alexaapimodels.RTCDataChannel, 0, len(payload.MediaStreams.Data))
	for _, channel := range payload.MediaStreams.Data {
		data = append(data, alexaapimodels.RTCDataChannel{Label: channel.Label})
	}

	return &alexaapimodels.RTCSessionInitiate{
		SessionID:     payload.SessionId,
		SessionDomain: payload.SessionDomain,
		KeyExchange:   payload.KeyExchange,
		TrickleICE:    payload.TrickleICE,
		ICEServers:    iceServers,
		MediaStreams: alexaapimodels.RTCMediaStreams{
			BundlePolicy: payload.MediaStreams.BundlePolicy,
			Audio:        alexaapimodels.RTCMediaStream{Direction: payload.MediaStreams.Audio.Direction},
			Video:        alexaapimodels.RTCMediaStream{Direction: payload.MediaStreams.Video.Direction},
			Data:         data,
		},
	}, nil
}

// ParsePeerConnectionDirective decodes an RTCSC peer-connection directive.
func ParsePeerConnectionDirective(directive alexaapimodels.Directive) (*alexaapimodels.PeerConnectionDirective, error) {
	payload, err := directivePayload[alexamodels.PeerConnectionPayload](directive)
	if err != nil {
		return nil, err
	}

	converted := &alexaapimodels.PeerConnectionDirective{
		SessionID:     payload.SessionId,
		SessionDomain: payload.SessionDomain,
		IsProvisional: payload.IsProvisional,
		Answer:        convertWireSessionDescription(payload.Answer),
		Offer:         convertWireSessionDescription(payload.Offer),
	}

	return converted, nil
}

func convertWireSessionDescription(description *alexamodels.RTCSessionDescription) *alexaapimodels.RTCSessionDescription {
	if description == nil {
		return nil
	}

	return &alexaapimodels.RTCSessionDescription{Format: description.Format, Value: description.Value}
}

func viewerCapabilitiesToWire(caps alexaapimodels.ViewerCapabilities) (alexamodels.ViewerCapabilities, error) {
	if caps.EnvelopeVersion == "" {
		return alexamodels.ViewerCapabilities{}, &alexaapimodels.BadRequestError{
			Message: "capability envelopeVersion is required",
			Err:     nil,
		}
	}

	if len(caps.Capabilities) == 0 {
		return alexamodels.ViewerCapabilities{}, &alexaapimodels.BadRequestError{
			Message: "at least one capability is required",
			Err:     nil,
		}
	}

	legacy := caps.LegacyFlags
	if legacy == nil {
		legacy = struct{}{}
	}
	legacyFlags, err := json.Marshal(legacy)
	if err != nil {
		return alexamodels.ViewerCapabilities{}, &alexaapimodels.BadRequestError{
			Message: "encode capability legacyFlags",
			Err:     err,
		}
	}

	capabilities := make([]alexamodels.ViewerCapability, len(caps.Capabilities))
	for index, capability := range caps.Capabilities {
		if capability.Type == "" || capability.Interface == "" || capability.Version == "" {
			return alexamodels.ViewerCapabilities{}, &alexaapimodels.BadRequestError{
				Message: "each capability requires type, interface, and version",
				Err:     nil,
			}
		}

		var rawConfigurations alexamodels.AVSRawJSON
		if capability.Configurations != nil {
			configurations, marshalErr := json.Marshal(capability.Configurations)
			if marshalErr != nil {
				return alexamodels.ViewerCapabilities{}, &alexaapimodels.BadRequestError{
					Message: "encode capability configurations",
					Err:     marshalErr,
				}
			}

			rawConfigurations = alexamodels.AVSRawJSON(configurations)
		}

		capabilities[index] = alexamodels.ViewerCapability{
			Type:           capability.Type,
			InterfaceName:  capability.Interface,
			Version:        capability.Version,
			Configurations: rawConfigurations,
		}
	}

	return alexamodels.ViewerCapabilities{
		EnvelopeVersion: caps.EnvelopeVersion,
		LegacyFlags:     legacyFlags,
		Capabilities:    capabilities,
	}, nil
}
