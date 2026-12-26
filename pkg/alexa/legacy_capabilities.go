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
type legacyCapabilities map[string]legacyDescription

// legacyDescription is everything the legacy entries say about one instance.
type legacyDescription struct {
	ordered, modes, armStates, bounds, unit, presets interface{}

	names     []alexaapimodels.NameValue
	semantics *alexaapimodels.FeatureSemantics
	verified  []string // Directives that need verification.
}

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

		index[identity] = index[identity].with(payload)
	}

	return index
}

// with adds another entry of the same instance. A value that the later entry
// lacks is kept.
func (d legacyDescription) with(payload alexamodels.LegacyCapabilityPayload) legacyDescription {
	configuration, _ := decodeLegacy[alexamodels.LegacyCapabilityConfiguration](payload.AdditionalProperties["configuration"])

	for _, member := range []struct {
		known *interface{}
		later interface{}
	}{
		{&d.ordered, configuration.Ordered},
		{&d.modes, configuration.SupportedModes},
		{&d.armStates, configuration.SupportedArmStates},
		{&d.bounds, configuration.SupportedRange},
		{&d.unit, configuration.UnitOfMeasure},
		{&d.presets, configuration.Presets},
	} {
		entries, isList := member.later.([]interface{})
		if member.later != nil && (!isList || len(entries) > 0) {
			*member.known = member.later
		}
	}

	names := legacyNames(payload.AdditionalProperties["capabilityResources"])
	if len(names) > 0 {
		d.names = names
	}

	semantics := legacySemantics(payload.AdditionalProperties["semantics"])
	if semantics != nil && d.semantics != nil {
		if len(semantics.Actions) == 0 {
			semantics.Actions = d.semantics.Actions
		}

		if len(semantics.States) == 0 {
			semantics.States = d.semantics.States
		}
	}

	if semantics != nil {
		d.semantics = semantics
	}

	for _, verification := range decodeEach[alexamodels.LegacyCapabilityVerification](payload.AdditionalProperties["verificationsRequired"]) {
		d.verified = append(d.verified, verification.Directive)
	}

	return d
}

func (c legacyCapabilities) enrichAll(features []alexaapimodels.Feature) {
	for i := range features {
		c.enrich(&features[i])
	}
}

// enrich adds what the legacy description knows about a feature and the feature
// itself lacks.
func (c legacyCapabilities) enrich(feature *alexaapimodels.Feature) {
	description, ok := c[featureIdentity(*feature)]
	if !ok {
		return
	}

	if feature.Config == nil {
		feature.Config = &alexaapimodels.FeatureConfig{}
	}

	//nolint:exhaustive // Only features in legacyControllerFeatures are indexed.
	switch feature.Name {
	case alexaapimodels.FeatureNameMode:
		enrichModes(feature.Config, description)
	case alexaapimodels.FeatureNameRange:
		enrichRange(feature.Config, description)
	case alexaapimodels.FeatureNameSecurityPanel:
		enrichArmStates(feature.Config, description)
	}

	enrichName(feature, description.names)

	if *feature.Config == (alexaapimodels.FeatureConfig{}) {
		feature.Config = nil
	}

	feature.Semantics = description.semantics
	markVerifications(feature.Operations, description.verified)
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

func enrichModes(config *alexaapimodels.FeatureConfig, legacy legacyDescription) {
	var options []alexaapimodels.ModeOption

	for _, mode := range decodeEach[alexamodels.LegacyCapabilityMode](legacy.modes) {
		if mode.Value != "" {
			options = append(options, alexaapimodels.ModeOption{Value: mode.Value, FriendlyNames: legacyNames(mode.ModeResources)})
		}
	}

	ordered, _ := legacy.ordered.(bool)

	if config.Mode == nil || len(config.Mode.Options) == 0 {
		if len(options) == 0 {
			return
		}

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

func enrichRange(config *alexaapimodels.FeatureConfig, legacy legacyDescription) {
	bounds, bounded := decodeLegacy[alexamodels.LegacyCapabilityRange](legacy.bounds)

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

	unit, _ := legacy.unit.(string)
	if config.Range.UnitOfMeasure == nil && unit != "" {
		config.Range.UnitOfMeasure = &alexaapimodels.NameValue{Type: alexaapimodels.NameValueTypeAsset, Value: unit}
	}

	if len(config.Range.Presets) > 0 {
		return
	}

	for _, preset := range decodeEach[alexamodels.LegacyCapabilityPreset](legacy.presets) {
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

func enrichArmStates(config *alexaapimodels.FeatureConfig, legacy legacyDescription) {
	if config.SecurityPanel != nil && len(config.SecurityPanel.SupportedArmStates) > 0 {
		return
	}

	var states []string

	for _, state := range decodeEach[alexamodels.LegacyCapabilityArmState](legacy.armStates) {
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
func markVerifications(operations []alexaapimodels.FeatureOperation, directives []string) {
	for _, directive := range directives {
		for i := range operations {
			if strings.EqualFold(operations[i].Name, directive) {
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
