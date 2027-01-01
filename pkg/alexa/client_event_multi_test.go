package alexa_test

import (
	"encoding/json"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

func TestParseEventsReturnsEveryRenderingUpdate(t *testing.T) {
	t.Parallel()

	makeMetadata := func(endpointID, state string) string {
		metadata := map[string]any{
			"metricName": "EndpointPower",
			"payload": map[string]any{
				"data": map[string]any{
					"__typename": "Endpoint",
					"features": []any{map[string]any{
						"__typename": "Feature", "name": "power",
						"properties": []any{map[string]any{
							"__typename": "Power", "name": "powerState", "powerStateValue": state,
							"timeOfSample": "2025-12-02T05:17:49Z", "accuracy": "HIGH", "type": "RETRIEVABLE",
						}},
					}},
				},
				"entity": map[string]any{"__typename": "Endpoint", "id": endpointID},
			},
			"type": "UPDATE_ENTITY", "timestamp": "2025-12-02T05:17:49Z",
		}
		data, err := json.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}

	firstMetadata := makeMetadata("synthetic-endpoint-one", "ON")
	secondMetadata := makeMetadata("synthetic-endpoint-two", "OFF")
	raw := []byte(`{"data":{"directive":{"header":{"namespace":"Alexa.Mobile.Push","name":"RenderUpdate","messageId":"synthetic-multi"},"payload":{"renderingUpdates":[` +
		`{"route":"EventBus:AlexaMobile::FDAL","resourceMetadata":` + mustJSONString(firstMetadata) + `},` +
		`{"route":"EventBus:AlexaMobile::FDAL","resourceMetadata":` + mustJSONString(secondMetadata) + `}]}}}}`)

	var message alexamodels.Message
	if err := json.Unmarshal(raw, &message); err != nil {
		t.Fatal(err)
	}

	events, err := alexa.ParseEvents(&message)
	if err != nil {
		t.Fatal(err)
	}

	secondPayload, ok := events[1].Payload.(*alexaapimodels.PowerPayload)
	if len(events) != 2 || events[0].EndpointID != "synthetic-endpoint-one" ||
		events[1].EndpointID != "synthetic-endpoint-two" ||
		events[0].Namespace != alexaapimodels.FeatureNamePower.EventNamespace() ||
		!ok || secondPayload.PowerState != "OFF" {
		t.Fatalf("unexpected multi-update events: %+v", events)
	}
}

func mustJSONString(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}

	return string(data)
}
