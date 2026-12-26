package alexa_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

type rtcRoundTripper func(*http.Request) (*http.Response, error)

func (f rtcRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// TestControl_RTCSession checks the request that starts or ends a camera's
// WebRTC session, and what the caller gets back, against golden files.
func TestControl_RTCSession(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name            string
		operation       alexaapimodels.FeatureOperationName
		payload         interface{}
		responsePayload string
		golden          string
	}{
		{
			name:      "offer with an answer",
			golden:    "rtc_session_answer.golden.json",
			operation: alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
			payload:   alexaapimodels.ControlRTCSessionOfferPayload{SessionID: "synthetic-session", SessionDomain: "", SDP: "synthetic-offer"},
			responsePayload: `{"__typename":"AnswerGeneratedForSessionResponse","type":"AnswerGeneratedForSessionResponse",` +
				`"sessionId":"synthetic-session","sessionDomain":"synthetic-domain","answer":{"format":"SDP","value":"synthetic-answer"}}`,
		},
		{
			name:      "offer accepted without an answer",
			golden:    "rtc_session_no_answer.golden.json",
			operation: alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
			payload: alexaapimodels.ControlRTCSessionOfferPayload{
				SessionID: "synthetic-session", SessionDomain: "synthetic-domain", SDP: "synthetic-offer",
			},
			responsePayload: `null`,
		},
		{
			name:      "offer with an empty answer",
			golden:    "rtc_session_no_answer.golden.json",
			operation: alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
			payload: alexaapimodels.ControlRTCSessionOfferPayload{
				SessionID: "synthetic-session", SessionDomain: "synthetic-domain", SDP: "synthetic-offer",
			},
			responsePayload: `{"__typename":"AnswerGeneratedForSessionResponse","answer":null}`,
		},
		{
			name:      "disconnect",
			golden:    "rtc_session_disconnect.golden.json",
			operation: alexaapimodels.FeatureOperationNameDisconnectSession,
			payload:   alexaapimodels.ControlRTCSessionDisconnectPayload{SessionID: "synthetic-session", SessionDomain: "synthetic-domain"},
			responsePayload: `{"__typename":"SessionDisconnectedResponse","type":"SessionDisconnectedResponse",` +
				`"sessionId":"synthetic-session","sessionDomain":"synthetic-domain"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var sent rtcControlRequest

			response, err := newRTCSession(t, test.responsePayload, &sent).Control(context.Background(), alexaapimodels.ControlRequest{
				Target:    &alexaapimodels.Endpoint{EndpointID: "synthetic-camera"},
				Namespace: alexaapimodels.FeatureNameRTCSession,
				Name:      test.operation,
				Payload:   test.payload,
			})
			if err != nil {
				t.Fatal(err)
			}

			compareRTCGolden(t, filepath.Join("testdata", test.golden), rtcExchange{Sent: sent, Received: response.FeatureControlResponses})
		})
	}
}

// rtcExchange is what went to Alexa and what the caller got back.
type rtcExchange struct {
	Sent     rtcControlRequest                           `json:"sent"`
	Received []alexaapimodels.FeatureControlResponseItem `json:"received"`
}

// compareRTCGolden compares an exchange with a golden file.
// Set ALEXA_UPDATE_GOLDEN=1 to rewrite it.
func compareRTCGolden(t *testing.T, path string, exchange rtcExchange) {
	t.Helper()

	got, err := json.MarshalIndent(exchange, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	if os.Getenv("ALEXA_UPDATE_GOLDEN") != "" {
		err = os.WriteFile(path, append(got, '\n'), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	//nolint:gosec // The path points to a checked-in synthetic fixture.
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(string(want)) != string(got) {
		t.Errorf("exchange differs from %s:\n%s", path, got)
	}
}

type rtcControlRequest struct {
	EndpointID    string          `json:"endpointId"`
	FeatureName   string          `json:"featureName"`
	OperationName string          `json:"featureOperationName"`
	Payload       json.RawMessage `json:"payload"`
}

func newRTCSession(t *testing.T, responsePayload string, sent *rtcControlRequest) *alexa.Session {
	t.Helper()

	transport := rtcRoundTripper(func(request *http.Request) (*http.Response, error) {
		var body struct {
			Variables struct {
				Input struct {
					Requests []rtcControlRequest `json:"featureControlRequests"`
				} `json:"input"`
			} `json:"variables"`
		}

		err := json.NewDecoder(request.Body).Decode(&body)
		if err != nil || len(body.Variables.Input.Requests) != 1 {
			t.Errorf("unreadable control request: %v", err)
		} else {
			*sent = body.Variables.Input.Requests[0]
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":{"setEndpointFeatures":{"errors":[],"featureControlResponses":[` +
				`{"endpointId":"synthetic-camera","featureName":"rtcSession","code":"SUCCESS","responsePayload":` + responsePayload + `}]}}}`)),
			Request: request,
		}, nil
	})

	client, err := alexa.NewClient(alexa.WithGraphQLBaseURL("https://graphql.synthetic.test"),
		alexa.WithHTTPClient(&http.Client{Transport: transport}))
	if err != nil {
		t.Fatal(err)
	}

	session, err := client.NewSession(alexa.WithBearerToken("synthetic-token"))
	if err != nil {
		t.Fatal(err)
	}

	return session
}
