package alexa

import (
	"encoding/json"
	"slices"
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

	for _, payload := range decodeEach[alexamodels.LegacyCapabilityPayload](capabilities) {
		if payload.InterfaceName == nil {
			continue
		}

		name, known := legacyControllerFeatures[*payload.InterfaceName]
		if !known {
			continue
		}

		instance, _ := payload.AdditionalProperties["instance"].(string)
		identity := featureIdentity(alexaapimodels.Feature{Name: name, Instance: instance})

		// An instance can be described twice. Members of the later entry win, but
		// one that the later entry lacks is kept.
		_, repeated := index[identity]
		if repeated && payload.AdditionalProperties == nil {
			continue
		}

		for member, value := range index[identity].AdditionalProperties {
			if isEmptyMember(payload.AdditionalProperties[member]) {
				payload.AdditionalProperties[member] = value
			}
		}

		index[identity] = payload
	}

	return index
}

func isEmptyMember(value interface{}) bool {
	members, _ := value.(map[string]interface{})
	entries, _ := value.([]interface{})

	return value == nil || (members != nil && len(members) == 0) || (entries != nil && len(entries) == 0)
}

func (c legacyCapabilities) enrichAll(features []alexaapimodels.Feature) {
	for i := range features {
		c.enrich(&features[i])
	}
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

	enrichName(feature, legacyNames(payload.AdditionalProperties["capabilityResources"]))

	if *feature.Config == (alexaapimodels.FeatureConfig{}) {
		feature.Config = nil
	}

	feature.Semantics = legacySemantics(payload.AdditionalProperties["semantics"])
	markVerifications(feature.Operations, payload.AdditionalProperties["verificationsRequired"])
}

// enrichName names a feature that has no name yet. A name alone is worth a
// configuration only for a toggle, which has no other accepted values.
func enrichName(feature *alexaapimodels.Feature, names []alexaapimodels.NameValue) {
	if len(names) == 0 {
		return
	}

	config := feature.Config
	if feature.Name == alexaapimodels.FeatureNameToggle && config.Toggle == nil {
		config.Toggle = &alexaapimodels.ToggleConfig{}
	}

	switch {
	case config.Toggle != nil && config.Toggle.FriendlyName == nil:
		config.Toggle.FriendlyName = &names[0]
	case config.Mode != nil && config.Mode.FriendlyName == nil:
		config.Mode.FriendlyName = &names[0]
	case config.Range != nil && config.Range.FriendlyName == nil:
		config.Range.FriendlyName = &names[0]
	}
}

func enrichModes(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, _ := decodeLegacy[alexamodels.LegacyCapabilityConfiguration](configuration)

	var options []alexaapimodels.ModeOption

	for _, mode := range decodeEach[alexamodels.LegacyCapabilityMode](legacy.SupportedModes) {
		if mode.Value != "" {
			options = append(options, alexaapimodels.ModeOption{Value: mode.Value, FriendlyNames: legacyNames(mode.ModeResources)})
		}
	}

	if len(options) == 0 {
		return
	}

	ordered, _ := legacy.Ordered.(bool)

	if config.Mode == nil || len(config.Mode.Options) == 0 {
		mode := &alexaapimodels.ModeConfig{Ordered: ordered, Options: options}

		if config.Mode != nil {
			mode.FriendlyName = config.Mode.FriendlyName
			mode.Ordered = ordered || config.Mode.Ordered
		}

		config.Mode = mode

		return
	}

	config.Mode.Ordered = config.Mode.Ordered || ordered

	for i := range config.Mode.Options {
		option := &config.Mode.Options[i]

		for _, described := range options {
			if described.Value == option.Value {
				option.FriendlyNames = appendMissingNames(option.FriendlyNames, described.FriendlyNames)
			}
		}
	}
}

func appendMissingNames(names, additions []alexaapimodels.NameValue) []alexaapimodels.NameValue {
	for _, name := range additions {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return names
}

func enrichRange(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, _ := decodeLegacy[alexamodels.LegacyCapabilityConfiguration](configuration)

	bounds, bounded := decodeLegacy[alexamodels.LegacyCapabilityRange](legacy.SupportedRange)

	if config.Range == nil {
		if !bounded || bounds.MaximumValue <= bounds.MinimumValue {
			return
		}

		config.Range = &alexaapimodels.RangeConfig{
			SupportedRange: &alexaapimodels.SupportedRange{
				MinimumValue: bounds.MinimumValue,
				MaximumValue: bounds.MaximumValue,
				Precision:    bounds.Precision,
			},
		}
	}

	unit, _ := legacy.UnitOfMeasure.(string)
	if config.Range.UnitOfMeasure == nil && unit != "" {
		config.Range.UnitOfMeasure = &alexaapimodels.NameValue{Type: alexaapimodels.NameValueTypeAsset, Value: unit}
	}

	if len(config.Range.Presets) > 0 {
		return
	}

	for _, preset := range decodeEach[alexamodels.LegacyCapabilityPreset](legacy.Presets) {
		if preset.RangeValue == nil {
			continue
		}

		option := alexaapimodels.RangePreset{RangeValue: *preset.RangeValue}
		if names := legacyNames(preset.PresetResources); len(names) > 0 {
			option.FriendlyName = &names[0]
		}

		config.Range.Presets = append(config.Range.Presets, option)
	}
}

func enrichArmStates(config *alexaapimodels.FeatureConfig, configuration interface{}) {
	legacy, _ := decodeLegacy[alexamodels.LegacyCapabilityConfiguration](configuration)

	if config.SecurityPanel != nil && len(config.SecurityPanel.SupportedArmStates) > 0 {
		return
	}

	var states []string

	for _, state := range decodeEach[alexamodels.LegacyCapabilityArmState](legacy.SupportedArmStates) {
		if state.Value != "" {
			states = append(states, state.Value)
		}
	}

	if len(states) > 0 {
		config.SecurityPanel = &alexaapimodels.SecurityPanelConfig{SupportedArmStates: states}
	}
}

// legacyNames returns asset IDs before text, because they mean the same in every language.
func legacyNames(raw interface{}) []alexaapimodels.NameValue {
	var assets, texts []alexaapimodels.NameValue

	resources, _ := decodeLegacy[alexamodels.LegacyCapabilityResources](raw)

	for _, name := range decodeEach[alexamodels.LegacyCapabilityName](resources.FriendlyNames) {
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
	legacy, _ := decodeLegacy[alexamodels.LegacyCapabilitySemantics](raw)
	semantics := &alexaapimodels.FeatureSemantics{}

	for _, mapping := range decodeEach[alexamodels.LegacyCapabilityActionMapping](legacy.ActionMappings) {
		if len(mapping.Actions) == 0 || mapping.Directive.Name == "" {
			continue
		}

		semantics.Actions = append(semantics.Actions, alexaapimodels.SemanticAction{
			Actions: mapping.Actions, Directive: mapping.Directive.Name, Payload: mapping.Directive.Payload,
		})
	}

	for _, mapping := range decodeEach[alexamodels.LegacyCapabilityStateMapping](legacy.StateMappings) {
		if len(mapping.States) == 0 || (mapping.Value == nil && mapping.Range == nil) {
			continue
		}

		state := alexaapimodels.SemanticState{States: mapping.States, Value: mapping.Value}
		if mapping.Range != nil {
			state.Between = &alexaapimodels.SemanticRange{
				MinimumValue: mapping.Range.MinimumValue, MaximumValue: mapping.Range.MaximumValue,
			}
		}

		semantics.States = append(semantics.States, state)
	}

	if len(semantics.Actions)+len(semantics.States) == 0 {
		return nil
	}

	return semantics
}

// markVerifications flags the operations whose directive needs verification.
// Directives and operations differ only in case, as in SetMode and setMode.
func markVerifications(operations []alexaapimodels.FeatureOperation, raw interface{}) {
	for _, verification := range decodeEach[alexamodels.LegacyCapabilityVerification](raw) {
		for i := range operations {
			if strings.EqualFold(operations[i].Name, verification.Directive) {
				operations[i].VerificationRequired = true
			}
		}
	}
}

// decodeEach reads the entries of a list one at a time and skips the unreadable ones.
func decodeEach[T any](raw interface{}) []T {
	entries, _ := raw.([]interface{})
	values := make([]T, 0, len(entries))

	for _, entry := range entries {
		value, ok := decodeLegacy[T](entry)
		if ok {
			values = append(values, value)
		}
	}

	return values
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
