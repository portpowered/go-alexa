//nolint:testpackage // Checks the private converters directly.
package alexa

import (
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	"github.com/portpowered/go-alexa/pkg/dependencies/graphql"
)

func TestDisplayCategoriesKeepWhatAlexaReported(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reported string
		want     alexaapimodels.EndpointDisplayCategory
	}{
		{"LIGHT", alexaapimodels.EndpointDisplayCategoryLight},
		{"OTHER", alexaapimodels.EndpointDisplayCategoryOther},
		{"SYNTHETIC_UNKNOWN", alexaapimodels.EndpointDisplayCategoryOther},
		{"", alexaapimodels.EndpointDisplayCategoryOther},
	}

	for _, test := range tests {
		var detailed graphql.EndpointsEndpointsEndpointsResponseItemsEndpointDisplayCategories

		detailed.Primary.Value = test.reported

		var listed gqlListEndpointDisplayCategories

		listed.Primary.Value = test.reported

		for name, got := range map[string]alexaapimodels.DisplayCategories{
			"endpoints": convertDisplayCategories(detailed),
			"list":      convertListEndpointDisplayCategories(listed),
		} {
			if got.Primary != test.want || got.ReportedPrimary != test.reported {
				t.Errorf("%s: %q became %q, reported as %q", name, test.reported, got.Primary, got.ReportedPrimary)
			}
		}
	}
}
