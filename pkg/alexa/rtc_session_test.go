package alexa_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

type rtcRoundTripper func(*http.Request) (*http.Response, error)

func (f rtcRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// TestControl_RTCSession checks the request that starts or ends a camera's
// WebRTC session, and that an answer reaches the caller.
func TestControl_RTCSession(t *testing.T) {
	t.Parallel()

	answer := &alexaapimodels.RTCSessionAnswer{
		SessionID: "synthetic-session", SessionDomain: "synthetic-domain", Format: "SDP", SDP: "synthetic-answer",
	}

	for _, test := range []struct {
		name            string
		operation       alexaapimodels.FeatureOperationName
		payload         interface{}
		responsePayload string
		wantRequest     string
		wantAnswer      *alexaapimodels.RTCSessionAnswer
	}{
		{
			name:      "offer with an answer",
			operation: alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
			payload:   alexaapimodels.ControlRTCSessionOfferPayload{SessionID: "synthetic-session", SessionDomain: "", SDP: "synthetic-offer"},
			responsePayload: `{"__typename":"AnswerGeneratedForSessionResponse","type":"AnswerGeneratedForSessionResponse",` +
				`"sessionId":"synthetic-session","sessionDomain":"synthetic-domain","answer":{"format":"SDP","value":"synthetic-answer"}}`,
			wantRequest: `{"offer":{"format":"SDP","value":"synthetic-offer"},"sessionDomain":"","sessionId":"synthetic-session"}`,
			wantAnswer:  answer,
		},
		{
			name:      "offer accepted without an answer",
			operation: alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
			payload: alexaapimodels.ControlRTCSessionOfferPayload{
				SessionID: "synthetic-session", SessionDomain: "synthetic-domain", SDP: "synthetic-offer",
			},
			responsePayload: `null`,
			wantRequest: `{"offer":{"format":"SDP","value":"synthetic-offer"},` +
				`"sessionDomain":"synthetic-domain","sessionId":"synthetic-session"}`,
			wantAnswer: nil,
		},
		{
			name:      "disconnect",
			operation: alexaapimodels.FeatureOperationNameDisconnectSession,
			payload:   alexaapimodels.ControlRTCSessionDisconnectPayload{SessionID: "synthetic-session", SessionDomain: "synthetic-domain"},
			responsePayload: `{"__typename":"SessionDisconnectedResponse","type":"SessionDisconnectedResponse",` +
				`"sessionId":"synthetic-session","sessionDomain":"synthetic-domain"}`,
			wantRequest: `{"sessionDomain":"synthetic-domain","sessionId":"synthetic-session"}`,
			wantAnswer:  nil,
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

			if sent.EndpointID != "synthetic-camera" || sent.FeatureName != "rtcSession" ||
				sent.OperationName != string(test.operation) || string(sent.Payload) != test.wantRequest {
				t.Errorf("sent %+v with payload %s, want payload %s", sent, sent.Payload, test.wantRequest)
			}

			if len(response.FeatureControlResponses) != 1 || response.FeatureControlResponses[0].Code != "SUCCESS" {
				t.Fatalf("responses = %+v", response.FeatureControlResponses)
			}

			got, _ := response.FeatureControlResponses[0].ResponsePayload.(*alexaapimodels.RTCSessionAnswer)
			if !reflect.DeepEqual(got, test.wantAnswer) {
				t.Errorf("answer = %+v, want %+v", got, test.wantAnswer)
			}
		})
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
