package webrtc

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

// BuildPTZDirective constructs the data-channel JSON envelope for a pan or
// tilt adjustment. messageID and correlationToken are exposed for deterministic
// replay tests; production callers should use BuildPTZDirective.
func buildPTZDirective(
	instance string,
	delta int,
	messageID string,
	correlationToken string,
) alexaapimodels.PTZDirectiveContainer {
	if messageID == "" {
		messageID = uuid.NewString()
	}

	if correlationToken == "" {
		correlationToken = uuid.NewString()
	}

	return alexaapimodels.PTZDirectiveContainer{
		Directive: alexaapimodels.PTZDirective{
			Header: alexaapimodels.PTZDirectiveHeader{
				Namespace:        alexamodels.LegacyRangeControllerInterface,
				Name:             alexamodels.FeatureDefaultOperationNameAdjustRangeValue,
				MessageID:        messageID,
				Instance:         instance,
				PayloadVersion:   "3",
				CorrelationToken: correlationToken,
			},
			Payload: alexaapimodels.PTZAdjustRangePayload{
				RangeValueDelta:        delta,
				RangeValueDeltaDefault: false,
			},
		},
	}
}

// BuildPTZDirective builds a data-channel PTZ JSON message with fresh IDs.
func BuildPTZDirective(instance string, delta int) ([]byte, error) {
	message, err := json.Marshal(buildPTZDirective(instance, delta, "", ""))
	if err != nil {
		return nil, fmt.Errorf("webrtc: encode PTZ directive: %w", err)
	}

	return message, nil
}

// BuildPanDirective builds a Camera.Pan data-channel message.
func BuildPanDirective(delta int) ([]byte, error) {
	return BuildPTZDirective("Camera.Pan", delta)
}

// BuildTiltDirective builds a Camera.Tilt data-channel message.
func BuildTiltDirective(delta int) ([]byte, error) {
	return BuildPTZDirective("Camera.Tilt", delta)
}
