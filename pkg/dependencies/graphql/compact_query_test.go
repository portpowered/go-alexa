//nolint:testpackage // Generated operation constants and the adapter are package internals.
package graphql

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// maxStateRequestBytes leaves room for headers and a bearer token within an
// initial TCP congestion window of ten 1,420-byte segments.
const maxStateRequestBytes = 8 << 10

func TestCompactQuery_PreservesEveryToken(t *testing.T) {
	t.Parallel()

	for name, document := range map[string]string{
		"Endpoints":                       Endpoints_Operation,
		"GetEndpoint":                     GetEndpoint_Operation,
		"ListEndpoints":                   ListEndpoints_Operation,
		"ListEndpointsWithStates":         ListEndpointsWithStates_Operation,
		"RequestEndpointQualityOfService": RequestEndpointQualityOfService_Operation,
		"SetEndpointFeatures":             SetEndpointFeatures_Operation,
		"SetLockFeature":                  SetLockFeature_Operation,
		"Subscribe":                       Subscribe_Operation,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			compact := compactQuery(document)
			if len(compact) >= len(document) {
				t.Fatalf("compact document has %d bytes, original %d", len(compact), len(document))
			}

			if strings.ContainsAny(compact, "\n\t") || strings.Contains(compact, "  ") {
				t.Errorf("compact document keeps indentation: %q", compact)
			}

			if !slices.Equal(strings.Fields(compact), strings.Fields(document)) {
				t.Errorf("compact document changed a token: %q", compact)
			}
		})
	}
}

func TestCompactQuery_KeepsDocumentsWithSignificantWhitespace(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		"query {\n  a(text: \"two  spaces\")\n}",
		"query {\n  a # comment\n  b\n}",
	} {
		if got := compactQuery(document); got != document {
			t.Errorf("compactQuery(%q) = %q, want it unchanged", document, got)
		}
	}
}

func TestListEndpointsWithStates_RequestFitsInitialWindow(t *testing.T) {
	t.Parallel()

	bodies := make(chan []byte, 1)

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}

		bodies <- body

		_, _ = io.WriteString(writer, `{"data":{"listEndpoints":{"endpoints":[]}}}`)
	}))
	defer server.Close()

	adapter := &genqlientClientAdapter{
		baseURL:    server.URL,
		httpClient: server.Client(),
		getToken:   func(context.Context) (string, error) { return "token", nil },
	}

	_, err := ListEndpointsWithStates(context.Background(), adapter, testListEndpointsInput([]string{"endpoint-1"}, nil))
	if err != nil {
		t.Fatalf("ListEndpointsWithStates: %v", err)
	}

	body := <-bodies
	if len(body) > maxStateRequestBytes {
		t.Errorf("state request has %d bytes, want at most %d", len(body), maxStateRequestBytes)
	}

	var request struct {
		OperationName string `json:"operationName"`
		Query         string `json:"query"`
	}

	err = json.Unmarshal(body, &request)
	if err != nil {
		t.Fatalf("decode request: %v", err)
	}

	if request.OperationName != "ListEndpointsWithStates" || request.Query != compactQuery(ListEndpointsWithStates_Operation) {
		t.Errorf("unexpected request %q: %s", request.OperationName, request.Query)
	}
}
