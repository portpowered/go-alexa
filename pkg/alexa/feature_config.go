package alexa

import (
	"encoding/json"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	"github.com/portpowered/go-alexa/pkg/dependencies/graphql"
)

type (
	gqlFeatureConfiguration              = graphql.EndpointsEndpointsEndpointsResponseItemsEndpointFeaturesFeatureConfiguration
	gqlActionConfiguration               = graphql.EndpointsEndpointsEndpointsResponseItemsEndpointFeaturesFeatureConfigurationActionConfiguration
	gqlModeConfiguration                 = graphql.EndpointsEndpointsEndpointsResponseItemsEndpointFeaturesFeatureConfigurationModeConfiguration
	gqlSecurityPanelConfiguration        = graphql.EndpointsEndpointsEndpointsResponseItemsEndpointFeaturesFeatureConfigurationSecurityPanelConfiguration
	gqlToggleConfiguration               = graphql.EndpointsEndpointsEndpointsResponseItemsEndpointFeaturesFeatureConfigurationToggleConfiguration
	gqlStateFeatureActionConfiguration   = graphql.ListEndpointsWithStatesListEndpointsListEndpointsResponseEndpointsEndpointFeaturesFeatureConfigurationActionConfiguration
	gqlStateFeatureModeConfiguration     = graphql.ListEndpointsWithStatesListEndpointsListEndpointsResponseEndpointsEndpointFeaturesFeatureConfigurationModeConfiguration
	gqlStateFeatureToggleConfiguration   = graphql.ListEndpointsWithStatesListEndpointsListEndpointsResponseEndpointsEndpointFeaturesFeatureConfigurationToggleConfiguration
	gqlFeatureConfigurationPresetsPreset = gqlEndpointFeaturesFeatureConfigurationRangeConfigurationPresetsPreset
)

// convertFeatureConfig keeps what a feature accepts from a discovery response.
func convertFeatureConfig(input gqlFeatureConfiguration) *alexaapimodels.FeatureConfig {
	switch config := input.(type) {
	case *gqlEndpointFeaturesFeatureConfigurationRangeConfiguration:
		return &alexaapimodels.FeatureConfig{Range: convertRangeConfig(config)}
	case *gqlModeConfiguration:
		return &alexaapimodels.FeatureConfig{Mode: convertModeConfig(config)}
	case *gqlToggleConfiguration:
		return &alexaapimodels.FeatureConfig{Toggle: &alexaapimodels.ToggleConfig{
			FriendlyName: convertNameValueObject(config.FriendlyName.Type, config.FriendlyName.Value.Text),
		}}
	case *gqlActionConfiguration:
		return &alexaapimodels.FeatureConfig{Action: convertActionConfig(config)}
	case *gqlSecurityPanelConfiguration:
		return &alexaapimodels.FeatureConfig{SecurityPanel: convertSecurityPanelConfig(config)}
	default:
		return nil
	}
}

// convertStateFeatureConfig does the same for a state response. Both documents
// select the same fields, so the state variant is read as the discovery one.
func convertStateFeatureConfig(input gqlStateFeatureConfiguration) *alexaapimodels.FeatureConfig {
	switch config := input.(type) {
	case *gqlStateRangeConfiguration:
		return convertFeatureConfig(sameSelection(config, new(gqlEndpointFeaturesFeatureConfigurationRangeConfiguration)))
	case *gqlStateFeatureModeConfiguration:
		return convertFeatureConfig(sameSelection(config, new(gqlModeConfiguration)))
	case *gqlStateFeatureToggleConfiguration:
		return convertFeatureConfig(sameSelection(config, new(gqlToggleConfiguration)))
	case *gqlStateFeatureActionConfiguration:
		return convertFeatureConfig(sameSelection(config, new(gqlActionConfiguration)))
	default:
		return nil
	}
}

// sameSelection copies between two generated types that select the same GraphQL
// fields. It returns nil when they do not match.
//
//nolint:ireturn // The generated configuration union is an interface.
func sameSelection(source, destination gqlFeatureConfigurationSource) gqlFeatureConfiguration {
	data, err := json.Marshal(source)
	if err != nil {
		return nil
	}

	err = json.Unmarshal(data, destination)
	if err != nil {
		return nil
	}

	config, _ := destination.(gqlFeatureConfiguration)

	return config
}

// gqlFeatureConfigurationSource is any member of a generated configuration union.
type gqlFeatureConfigurationSource interface{ GetTypename() string }

func convertRangeConfig(config *gqlEndpointFeaturesFeatureConfigurationRangeConfiguration) *alexaapimodels.RangeConfig {
	presets := make([]alexaapimodels.RangePreset, 0, len(config.Presets))
	for _, preset := range config.Presets {
		presets = append(presets, convertRangePreset(preset))
	}

	return &alexaapimodels.RangeConfig{
		FriendlyName:  convertNameValueObject(config.FriendlyName.Type, config.FriendlyName.Value.Text),
		UnitOfMeasure: convertNameValueObject(config.UnitOfMeasure.Type, config.UnitOfMeasure.Value.Text),
		SupportedRange: &alexaapimodels.SupportedRange{
			MinimumValue: config.SupportedRange.MinimumValue,
			MaximumValue: config.SupportedRange.MaximumValue,
			Precision:    config.SupportedRange.Precision,
		},
		Presets: presets,
	}
}

func convertRangePreset(preset gqlFeatureConfigurationPresetsPreset) alexaapimodels.RangePreset {
	name := preset.PresetResources.FriendlyName

	return alexaapimodels.RangePreset{
		RangeValue:   preset.RangeValue,
		FriendlyName: convertNameValueObject(name.Type, name.Value.Text),
	}
}

func convertModeConfig(config *gqlModeConfiguration) *alexaapimodels.ModeConfig {
	options := make([]alexaapimodels.ModeOption, 0, len(config.ModeOptions))

	for _, mode := range config.ModeOptions {
		if mode.Value == "" {
			continue // a null entry decodes to a zero value
		}

		name := mode.ModeResources.FriendlyName
		options = append(options, alexaapimodels.ModeOption{
			Value:         mode.Value,
			FriendlyNames: appendName(nil, convertNameValueObject(name.Type, name.Value.Text)),
		})
	}

	return &alexaapimodels.ModeConfig{
		FriendlyName: convertNameValueObject(config.FriendlyName.Type, config.FriendlyName.Value.Text),
		Ordered:      config.Order == graphql.OrderValueOrdered,
		Options:      options,
	}
}

func convertActionConfig(config *gqlActionConfiguration) *alexaapimodels.ActionConfig {
	states := make([]string, 0, len(config.Action.SupportedStates))

	for _, state := range config.Action.SupportedStates {
		if state != "" {
			states = append(states, string(state))
		}
	}

	actions := make([]alexaapimodels.ActionOption, 0, len(config.Action.SupportedActions))

	for _, action := range config.Action.SupportedActions {
		if action.Id == "" {
			continue // a null entry decodes to a zero value
		}

		option := alexaapimodels.ActionOption{ID: action.Id}
		for _, name := range action.FriendlyNames {
			option.FriendlyNames = appendName(option.FriendlyNames, convertNameValueObject(name.Type, name.Value.Text))
		}

		actions = append(actions, option)
	}

	return &alexaapimodels.ActionConfig{SupportedStates: states, Actions: actions}
}

func convertSecurityPanelConfig(config *gqlSecurityPanelConfiguration) *alexaapimodels.SecurityPanelConfig {
	states := make([]string, 0, len(config.SupportedArmStates))

	for _, state := range config.SupportedArmStates {
		if state.Value != "" {
			states = append(states, string(state.Value))
		}
	}

	return &alexaapimodels.SecurityPanelConfig{SupportedArmStates: states}
}

func appendName(names []alexaapimodels.NameValue, name *alexaapimodels.NameValue) []alexaapimodels.NameValue {
	if name == nil || name.Value == "" {
		return names
	}

	return append(names, *name)
}
