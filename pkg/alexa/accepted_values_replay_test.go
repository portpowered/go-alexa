package alexa_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	replay "github.com/portpowered/go-alexa/pkg/testing"
)

// TestListEndpoints_KeepsAcceptedValues compares discovery and a state
// read with a golden file.
// Set ALEXA_UPDATE_GOLDEN=1 to rewrite it.
func TestListEndpoints_KeepsAcceptedValues(t *testing.T) {
	t.Parallel()

	player, err := replay.LoadSyntheticReplay(
		filepath.Join("..", "..", "tests", "replay", "fixtures", "synthetic", "alexa-accepted-values.json"))
	if err != nil {
		t.Fatal(err)
	}

	client, err := alexa.NewClient(alexa.WithGraphQLBaseURL("https://graphql.synthetic.test"),
		alexa.WithAlexaWebBaseURL("https://web.synthetic.test"),
		alexa.WithHTTPClient(&http.Client{Transport: player}))
	if err != nil {
		t.Fatal(err)
	}

	session, err := client.NewSession(alexa.WithBearerToken("synthetic-graphql-token"))
	if err != nil {
		t.Fatal(err)
	}

	discovered, err := session.ListEndpoints(context.Background(), alexaapimodels.EndpointQuery{})
	if err != nil {
		t.Fatal(err)
	}

	stateful, err := session.ListEndpoints(context.Background(), alexaapimodels.EndpointQuery{
		EndpointIDs:   []string{"synthetic-states"},
		IncludeFields: &alexaapimodels.EndpointIncludeFields{Properties: true, Features: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	err = player.AssertConsumed()
	if err != nil {
		t.Fatal(err)
	}

	features := make(map[string][]alexaapimodels.Feature, len(discovered.Results)+len(stateful.Results))
	for _, endpoint := range append(discovered.Results, stateful.Results...) {
		features[endpoint.EndpointID] = endpoint.Features
	}

	got, err := json.MarshalIndent(features, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	golden := filepath.Join("testdata", "accepted_values.golden.json")
	if os.Getenv("ALEXA_UPDATE_GOLDEN") != "" {
		err = os.WriteFile(golden, append(got, '\n'), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	//nolint:gosec // The path points to a checked-in synthetic fixture.
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(string(want)) != string(got) {
		t.Errorf("accepted values differ from %s:\n%s", golden, got)
	}

	// Customers name the targets of an action, so they must not be carried along.
	if strings.Contains(string(got), "Synthetic customer room") {
		t.Error("discovery kept an action target name")
	}
}
