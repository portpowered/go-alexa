package webrtc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

type webrtcReplayCase struct {
	Source           string `json:"source"`
	Operation        string `json:"operation"`
	Offer            string `json:"offer,omitempty"`
	Answer           string `json:"answer,omitempty"`
	Expected         string `json:"expected,omitempty"`
	Instance         string `json:"instance,omitempty"`
	Delta            int    `json:"delta,omitempty"`
	MessageID        string `json:"messageId,omitempty"`
	CorrelationToken string `json:"correlationToken,omitempty"`
}

func loadWebRTCReplayCases(t *testing.T) []webrtcReplayCase {
	t.Helper()

	path := filepath.Join("..", "..", "..", "tests", "replay", "fixtures", "synthetic", "alexa-webrtc.json")
	//nolint:gosec // The path points to a checked-in synthetic fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var cases []webrtcReplayCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}

	if len(cases) != 2 {
		t.Fatalf("expected 2 WebRTC replay cases, got %d", len(cases))
	}

	return cases
}

func TestWebRTCReplayMappings(t *testing.T) {
	t.Parallel()

	for _, testCase := range loadWebRTCReplayCases(t) {
		if testCase.Source != "synthetic" {
			t.Fatalf("%s has non-synthetic provenance", testCase.Operation)
		}

		switch testCase.Operation {
		case "normalizeAnswer":
			assertReplayNormalizedAnswer(t, testCase)
		case "ptzDirective":
			assertReplayPTZDirective(t, testCase)
		default:
			t.Fatalf("unknown WebRTC replay operation %q", testCase.Operation)
		}
	}
}

func assertReplayNormalizedAnswer(t *testing.T, testCase webrtcReplayCase) {
	t.Helper()

	description, err := DescribeSDP(testCase.Offer)
	if err != nil {
		t.Fatal(err)
	}

	if len(description.Media) != 3 || !description.DataChannelPresent ||
		description.Media[0].Kind != mediaKindAudio || description.Media[1].Kind != mediaKindVideo ||
		description.Media[2].Kind != mediaKindApplication ||
		description.BundleGroup != "0 1 2" {
		t.Fatalf("unexpected offer description: %+v", description)
	}

	normalized, err := NormalizeAnswer(testCase.Offer, testCase.Answer)
	if err != nil {
		t.Fatal(err)
	}

	if normalized != testCase.Expected {
		t.Fatalf("normalized answer mismatch:\ngot  %q\nwant %q", normalized, testCase.Expected)
	}

	normalizedDescription, err := DescribeSDP(normalized)
	if err != nil {
		t.Fatal(err)
	}

	if normalizedDescription.Media[0].Direction != "sendonly" ||
		normalizedDescription.Media[1].Direction != "sendonly" ||
		normalizedDescription.Media[2].Direction != "sendrecv" {
		t.Fatalf("unexpected normalized directions: %+v", normalizedDescription.Media)
	}
}

func assertReplayPTZDirective(t *testing.T, testCase webrtcReplayCase) {
	t.Helper()

	container := buildPTZDirective(testCase.Instance, testCase.Delta, testCase.MessageID, testCase.CorrelationToken)
	actual, err := json.Marshal(container)
	if err != nil {
		t.Fatal(err)
	}

	if string(actual) != testCase.Expected {
		t.Fatalf("PTZ directive mismatch:\ngot  %s\nwant %s", actual, testCase.Expected)
	}

	var expected alexaapimodels.PTZDirectiveContainer
	if err := json.Unmarshal([]byte(testCase.Expected), &expected); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(container, expected) {
		t.Fatalf("PTZ container mapping differs: %#v != %#v", container, expected)
	}

	generated, err := BuildPTZDirective("Camera.Tilt", 1)
	if err != nil {
		t.Fatal(err)
	}

	var generatedContainer alexaapimodels.PTZDirectiveContainer
	if err := json.Unmarshal(generated, &generatedContainer); err != nil {
		t.Fatal(err)
	}

	if generatedContainer.Directive.Header.Instance != "Camera.Tilt" ||
		generatedContainer.Directive.Payload.RangeValueDelta != 1 ||
		generatedContainer.Directive.Header.MessageID == "" ||
		generatedContainer.Directive.Header.CorrelationToken == "" {
		t.Fatalf("unexpected generated PTZ directive: %+v", generatedContainer)
	}
}
