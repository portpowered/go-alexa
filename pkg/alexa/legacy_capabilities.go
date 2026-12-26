package alexa

import (
	"encoding/json"
	"strings"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

// legacyCapabilities indexes an endpoint's legacy capability descriptions by
// feature name and instance. They repeat what the manufacturer declared, which
// includes the meanings of modes and ranges that the feature configuration omits.
type legacyCapabilities map[string]alexamodels.LegacyCapabilityPayload

// legacyControllerFeatures lists the legacy interfaces with accepted values.
//
//nolint:gochecknoglobals // Fixed lookup table.
var legacyControllerFeatures = map[string]alexaapimodels.FeatureName{
	alexamodels.LegacyModeControllerInterface:          alexaapimodels.FeatureNameMode,
	alexamodels.LegacyRangeControllerInterface:         alexaapimodels.FeatureNameRange,
	alexamodels.LegacyToggleControllerInterface:        alexaapimodels.FeatureNameToggle,
	alexamodels.LegacySecurityPanelControllerInterface: alexaapimodels.FeatureNameSecurityPanel,
}

func indexLegacyCapabilities(capabilities []interface{}) legacyCapabilities {
	index := make(legacyCapabilities)

	for _, capability := range capabilities {
		payload, decoded := decodeLegacy[alexamodels.LegacyCapabilityPayload](capability)
		if !decoded || payload.InterfaceName == nil {
			continue
		}

		name, known := legacyControllerFeatures[*payload.InterfaceName]
		if !known {
			continue
		}

		instance, _ := payload.AdditionalProperties["instance"].(string)
		index[featureIdentity(alexaapimodels.Feature{Name: name, Instance: instance})] = payload
	}

	return index
}

// enrich adds what the legacy description knows about a feature and the feature
// itself lacks. A member that cannot be read is skipped on its own.
func (c legacyCapabilities) enrich(feature *alexaapimodels.Feature) {
	payload, ok := c[featureIdentity(*feature)]
	if !ok {
		return
	}

	if feature.Config == nil {
		feature.Config = &alexaapimodels.FeatureConfig{}
	}

	configuration := payload.AdditionalProperties["configuration"]

	//nolint:exhaustive // Only features in legacyControllerFeatures are indexed.
	switch feature.Name {
	case alexaapimodels.FeatureNameMode:
		enrichModes(feature.Config, configuration)
	case alexaapimodels.FeatureNameRange:
		enrichRange(feature.Config, configuration)
	case alexaapimodels.FeatureNameSecurityPanel:
		enrichArmStates(feature.Config, configuration)
	}

	if *feature.Config == (alexaapimodels.FeatureConfig{}) {
		feature.Config = nil
	}

	feature.Semantics = legacySemantics(payload.AdditionalProperties["semantics"])
	markVerifications(feature.Operations, payload.AdditionalProperties["verificationsRequired"])
}

func enrichModes(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, ok := decodeLegacy[alexamodels.LegacyCapabilityModeConfiguration](configuration)
	if !ok || len(legacy.SupportedModes) == 0 {
		return
	}

	if config.Mode == nil || len(config.Mode.Options) == 0 {
		mode := &alexaapimodels.ModeConfig{Ordered: legacy.Ordered}
		if config.Mode != nil {
			mode.FriendlyName = config.Mode.FriendlyName
		}

		for _, supported := range legacy.SupportedModes {
			mode.Options = append(mode.Options, alexaapimodels.ModeOption{Value: supported.Value})
		}

		config.Mode = mode
	}

	names := make(map[string][]alexaapimodels.NameValue, len(legacy.SupportedModes))
	for _, supported := range legacy.SupportedModes {
		names[supported.Value] = legacyNames(supported.ModeResources)
	}

	for i := range config.Mode.Options {
		option := &config.Mode.Options[i]
		option.FriendlyNames = append(option.FriendlyNames, names[option.Value]...)
	}
}

func enrichRange(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, ok := decodeLegacy[alexamodels.LegacyCapabilityRangeConfiguration](configuration)
	if !ok || legacy.SupportedRange == nil || config.Range != nil {
		return
	}

	converted := &alexaapimodels.RangeConfig{
		SupportedRange: &alexaapimodels.SupportedRange{
			MinimumValue: legacy.SupportedRange.MinimumValue,
			MaximumValue: legacy.SupportedRange.MaximumValue,
			Precision:    legacy.SupportedRange.Precision,
		},
	}

	if legacy.UnitOfMeasure != "" {
		converted.UnitOfMeasure = &alexaapimodels.NameValue{
			Type: alexaapimodels.NameValueTypeAsset, Value: legacy.UnitOfMeasure,
		}
	}

	for _, preset := range legacy.Presets {
		option := alexaapimodels.RangePreset{RangeValue: preset.RangeValue}
		if names := legacyNames(preset.PresetResources); len(names) > 0 {
			option.FriendlyName = &names[0]
		}

		converted.Presets = append(converted.Presets, option)
	}

	config.Range = converted
}

func enrichArmStates(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, ok := decodeLegacy[alexamodels.LegacyCapabilitySecurityPanelConfiguration](configuration)
	if !ok || len(legacy.SupportedArmStates) == 0 || config.SecurityPanel != nil {
		return
	}

	panel := &alexaapimodels.SecurityPanelConfig{}
	for _, state := range legacy.SupportedArmStates {
		panel.SupportedArmStates = append(panel.SupportedArmStates, state.Value)
	}

	config.SecurityPanel = panel
}

// legacyNames returns asset IDs before text, because they mean the same in every language.
func legacyNames(resources *alexamodels.LegacyCapabilityResources) []alexaapimodels.NameValue {
	if resources == nil {
		return nil
	}

	var assets, texts []alexaapimodels.NameValue

	for _, name := range resources.FriendlyNames {
		switch {
		case name.Value == nil:
		case name.Value.AssetId != "":
			assets = append(assets, alexaapimodels.NameValue{Type: alexaapimodels.NameValueTypeAsset, Value: name.Value.AssetId})
		case name.Value.Text != "":
			texts = append(texts, alexaapimodels.NameValue{Type: alexaapimodels.NameValueTypePlain, Value: name.Value.Text})
		}
	}

	return append(assets, texts...)
}

func legacySemantics(raw interface{}) *alexaapimodels.FeatureSemantics {
	legacy, ok := decodeLegacy[alexamodels.LegacyCapabilitySemantics](raw)
	if !ok || len(legacy.ActionMappings)+len(legacy.StateMappings) == 0 {
		return nil
	}

	semantics := &alexaapimodels.FeatureSemantics{}
	for _, mapping := range legacy.ActionMappings {
		semantics.Actions = append(semantics.Actions, alexaapimodels.SemanticAction{
			Actions: mapping.Actions, Directive: mapping.Directive.Name, Payload: mapping.Directive.Payload,
		})
	}

	for _, mapping := range legacy.StateMappings {
		state := alexaapimodels.SemanticState{States: mapping.States, Value: mapping.Value}
		if mapping.Range != nil {
			state.Between = &alexaapimodels.SemanticRange{
				MinimumValue: mapping.Range.MinimumValue, MaximumValue: mapping.Range.MaximumValue,
			}
		}

		semantics.States = append(semantics.States, state)
	}

	return semantics
}

// markVerifications flags the operations whose directive needs verification.
// Directives and operations differ only in case, as in SetMode and setMode.
func markVerifications(operations []alexaapimodels.FeatureOperation, raw interface{}) {
	verifications, ok := decodeLegacy[[]alexamodels.LegacyCapabilityVerification](raw)
	if !ok {
		return
	}

	for _, verification := range verifications {
		for i := range operations {
			if strings.EqualFold(operations[i].Name, verification.Directive) {
				operations[i].VerificationRequired = true
			}
		}
	}
}

//nolint:ireturn // The caller selects the generated payload type.
func decodeLegacy[T any](raw interface{}) (T, bool) {
	var value T

	if raw == nil {
		return value, false
	}

	data, err := json.Marshal(raw)
	if err != nil {
		return value, false
	}

	err = json.Unmarshal(data, &value)
	if err != nil {
		var zero T

		return zero, false
	}

	return value, true
}
