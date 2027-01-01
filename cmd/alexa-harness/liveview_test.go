package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildPTZDirectivePayload(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(buildPTZDirectivePayload("Camera.Pan", 2))
	if err != nil {
		t.Fatal(err)
	}

	var envelope struct {
		Directive struct {
			Header struct {
				Namespace        string `json:"namespace"`
				Name             string `json:"name"`
				MessageID        string `json:"messageId"`
				Instance         string `json:"instance"`
				PayloadVersion   string `json:"payloadVersion"`
				CorrelationToken string `json:"correlationToken"`
			} `json:"header"`
			Payload struct {
				RangeValueDelta        int  `json:"rangeValueDelta"`
				RangeValueDeltaDefault bool `json:"rangeValueDeltaDefault"`
			} `json:"payload"`
		} `json:"directive"`
	}

	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}

	if envelope.Directive.Header.Namespace != "Alexa.RangeController" ||
		envelope.Directive.Header.Name != "AdjustRangeValue" ||
		envelope.Directive.Header.Instance != "Camera.Pan" ||
		envelope.Directive.Header.PayloadVersion != "3" ||
		envelope.Directive.Header.MessageID == "" ||
		envelope.Directive.Header.CorrelationToken == "" {
		t.Fatalf("unexpected PTZ header: %+v", envelope.Directive.Header)
	}

	if envelope.Directive.Payload.RangeValueDelta != 2 || envelope.Directive.Payload.RangeValueDeltaDefault {
		t.Fatalf("unexpected PTZ payload: %+v", envelope.Directive.Payload)
	}
}

func TestSummarizeDataChannelMessage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "directive envelope",
			data: `{"directive":{"header":{"namespace":"Alexa.RangeController","name":"AdjustRangeValue"}}}`,
			want: "Alexa.RangeController/AdjustRangeValue",
		},
		{
			name: "flat header",
			data: `{"header":{"namespace":"Alexa.Blackbird","name":"Metrics"}}`,
			want: "Alexa.Blackbird/Metrics",
		},
		{
			name: "opaque payload",
			data: `not-json`,
			want: "bytes:8",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := summarizeDataChannelMessage([]byte(testCase.data)); got != testCase.want {
				t.Fatalf("summarizeDataChannelMessage() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestPTZPayloadIsCompactJSON(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(buildPTZDirectivePayload("Camera.Tilt", -1))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), "\n") {
		t.Fatal("PTZ payload should serialize as compact single-line JSON")
	}
}
