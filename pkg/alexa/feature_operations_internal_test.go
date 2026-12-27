package alexa

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	graphql "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

// TestInstanceOperationsComeFromEitherList reads a synthetic device whose
// instances name their operations in one list, the other or neither.
func TestInstanceOperationsComeFromEitherList(t *testing.T) {
	t.Parallel()

	const features = `{"id":"device","endpointId":"device","features":[
		{"name":"range","instance":"Fan.Speed","operations":[],
			"featureOperations":[{"name":"setRangeValue"}]},
		{"name":"mode","instance":"Door","operations":null,
			"featureOperations":[{"name":"setMode","verificationsRequired":[{"type":"CONFIRMATION"}]}]},
		{"name":"toggle","instance":"Both","operations":[{"name":"turnOn"}],
			"featureOperations":[{"name":"turnOff"}]},
		{"name":"toggle","instance":"Swing","featureOperations":[{"name":"turnOn"}]},
		{"name":"action","instance":"Clean","featureOperations":[{"name":"invokeAction"}]},
		{"name":"percentage","instance":"Percentage","featureOperations":[{"name":"reportState"}]},
		{"name":"action","instance":"Neither"},
		{"name":"mode","featureOperations":[{"name":"setMode"}]},
		{"name":"rtcSession","operations":[],
			"featureOperations":[{"name":"initiateSessionWithOffer"}]}]}`

	want := map[string][]string{
		"Fan.Speed": {"setRangeValue"}, "Door": {"setMode"}, "Both": {"turnOn"}, "Neither": {}, "": {},
		"Swing": {"turnOn"}, "Clean": {"invokeAction"}, "Percentage": {},
	}
	check := func(t *testing.T, endpoint *alexaapimodels.Endpoint, verified bool) {
		t.Helper()

		got := make(map[string][]string)

		for _, feature := range endpoint.Features {
			if got[feature.Instance] == nil {
				got[feature.Instance] = []string{}
			}

			for _, operation := range feature.Operations {
				got[feature.Instance] = append(got[feature.Instance], operation.Name)

				if operation.VerificationRequired != (verified && feature.Instance == "Door") {
					t.Errorf("%s %s: verification required is %t", feature.Instance, operation.Name, operation.VerificationRequired)
				}
			}
		}

		if !reflect.DeepEqual(got, want) {
			t.Errorf("got operations %v, want %v", got, want)
		}
	}

	session := &Session{}
	data := endpointMergeData{deviceV2Map: map[string]*graphql.DeviceV2{}, includeFeatures: true, includeCapabilities: true}

	var discovered graphql.EndpointsEndpointsEndpointsResponseItemsEndpoint

	err := json.Unmarshal([]byte(features), &discovered)
	if err != nil {
		t.Fatal(err)
	}

	check(t, session.mergeEndpointWithoutStates(discovered, data), true)

	var stateful graphql.ListEndpointsWithStatesListEndpointsListEndpointsResponseEndpointsEndpoint

	err = json.Unmarshal([]byte(features), &stateful)
	if err != nil {
		t.Fatal(err)
	}

	check(t, session.mergeEndpointWithStates(stateful, data), false)
}
