package alexa

import (
	"context"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

const viewerScreenWidth = 1170

// SendEvent posts one AVS event through a short-lived session-owned HTTP/2
// connection object. The reusable Client does not retain event connections.
func (s *Session) SendEvent(
	ctx context.Context,
	req alexaapimodels.SendEventRequest,
) (*alexaapimodels.SendEventResponse, error) {
	req, err := normalizeSendEventRequest(req)
	if err != nil {
		return nil, err
	}

	conn, err := s.newEventConnection(nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	return conn.SendEvent(ctx, req)
}

// PublishViewerCapabilities publishes the viewer capability document needed
// before live-view events are accepted by the provider.
func (s *Session) PublishViewerCapabilities(
	ctx context.Context,
	caps alexaapimodels.ViewerCapabilities,
) error {
	wireCaps, err := viewerCapabilitiesToWire(caps)
	if err != nil {
		return err
	}

	if err := s.restClient.PublishCapabilities(ctx, wireCaps); err != nil {
		return &alexaapimodels.ConnectionError{Message: "publish viewer capabilities", Err: err}
	}

	return nil
}

// DefaultViewerCapabilities returns the capability document exercised by the
// live-view probe for this viewer device.
func DefaultViewerCapabilities() alexaapimodels.ViewerCapabilities {
	return alexaapimodels.ViewerCapabilities{
		EnvelopeVersion: "20160207",
		LegacyFlags: alexamodels.ViewerLegacyFlags{
			SupportsComms:                 true,
			SupportsArbitration:           true,
			ScreenWidth:                   viewerScreenWidth,
			SupportsScrubbing:             true,
			SupportsHomeAutomation:        true,
			SupportsDropinOutbound:        true,
			SupportsSIPOutboundCalling:    true,
			VoiceProfileSwitchingDisabled: true,
			SupportsDatamartNamespace:     alexamodels.ViewerDatamartNamespaceVox,
			SupportsPFMChanged:            true,
			SupportsTTSSpeechmarks:        true,
			FriendlyNameTemplate:          alexamodels.ViewerFriendlyNameTemplateVox,
			SupportsVideoCalling:          true,
			SupportsTargetPlatform:        alexamodels.ViewerTargetPlatformTablet,
			AxonSupport:                   true,
		},
		Capabilities: []alexaapimodels.ViewerCapability{
			{
				Type:      "AlexaInterface",
				Interface: "Alexa.Camera.LiveViewController",
				Version:   alexamodels.ViewerCapabilityVersionV22,
				Configurations: alexamodels.ViewerConfigurations{
					SupportedDisplayModes: []string{alexamodels.ViewerDisplayModeFullScreen},
					SupportedTalkModes:    []string{alexamodels.ViewerTalkModePressAndHold},
				},
			},
			{Type: "AlexaInterface", Interface: "Alexa.RTCSessionController", Version: alexamodels.ViewerCapabilityVersionV31},
			{
				Type:      "AlexaInterface",
				Interface: "Alexa.Mobile.Push",
				Version:   alexamodels.ViewerCapabilityVersionV11,
				Configurations: alexamodels.ViewerConfigurations{
					SupportedEventFormats: []alexamodels.ViewerEventFormat{
						{Name: alexamodels.ViewerEventFormatSmarthomeEvents, Version: alexamodels.ViewerEventFormatVersionOne},
					},
				},
			},
			{Type: "AlexaInterface", Interface: "Settings", Version: alexamodels.ViewerCapabilityVersionV10},
			{Type: "AlexaInterface", Interface: "System", Version: alexamodels.ViewerCapabilityVersionV10},
			{Type: "AlexaInterface", Interface: "Speaker", Version: alexamodels.ViewerCapabilityVersionV10},
			{Type: "AlexaInterface", Interface: "SpeechSynthesizer", Version: alexamodels.ViewerCapabilityVersionV10},
			{Type: "AlexaInterface", Interface: "SpeechRecognizer", Version: alexamodels.ViewerCapabilityVersionV21},
			{Type: "AlexaInterface", Interface: "AudioPlayer", Version: alexamodels.ViewerCapabilityVersionV13},
			{Type: "AlexaInterface", Interface: "PlaybackController", Version: alexamodels.ViewerCapabilityVersionV10},
			{Type: "AlexaInterface", Interface: "InteractionModel", Version: alexamodels.ViewerCapabilityVersionV11},
		},
	}
}
