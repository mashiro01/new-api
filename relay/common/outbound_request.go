package common

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CompileOutboundJSON chooses the original JSON only for an explicitly proven
// native route. Cross-format and unknown routes always use the converted DTO.
// Required target adaptation and explicit channel policy are then applied in
// the same order for both modes.
func CompileOutboundJSON(
	sourceJSON []byte,
	convertedRequest any,
	info *RelayInfo,
	passThroughEnabled bool,
) ([]byte, error) {
	convertedJSON, err := common.Marshal(convertedRequest)
	if err != nil {
		return nil, fmt.Errorf("marshal converted request: %w", err)
	}

	jsonData := convertedJSON
	isNative := info != nil &&
		info.FinalRequestRelayFormat != "" &&
		info.FinalRequestRelayFormat == info.RelayFormat
	if passThroughEnabled && isNative {
		jsonData = bytes.Clone(sourceJSON)
		jsonData, err = applyNativeRequiredAdaptation(jsonData, convertedJSON, info)
		if err != nil {
			return nil, err
		}
	}

	if info == nil {
		return jsonData, nil
	}
	disabledPaths := disabledFieldPathsPresent(jsonData, info)
	jsonData, err = RemoveDisabledFields(jsonData, info.ChannelOtherSettings, false)
	if err != nil {
		return nil, err
	}
	for _, path := range disabledPaths {
		info.RecordRequestPolicyDisposition(relayconvert.RequestFieldDisposition{
			Path:       jsonPath(path),
			Stage:      "channel_policy",
			Action:     relayconvert.RequestFieldDispositionDrop,
			ReasonCode: relayconvert.RequestFieldDispositionChannelPolicy,
		})
	}
	if len(info.ParamOverride) == 0 {
		return jsonData, nil
	}
	paramOverrideDispositions := paramOverridePolicyDispositions(info)
	jsonData, err = ApplyParamOverrideWithRelayInfo(jsonData, info)
	if err != nil {
		return nil, err
	}
	for _, disposition := range paramOverrideDispositions {
		info.RecordRequestPolicyDisposition(disposition)
	}
	return jsonData, nil
}

func disabledFieldPathsPresent(jsonData []byte, info *RelayInfo) []string {
	if info == nil {
		return nil
	}
	settings := info.ChannelOtherSettings
	candidates := []struct {
		path    string
		enabled bool
	}{
		{path: "service_tier", enabled: !settings.AllowServiceTier},
		{path: "inference_geo", enabled: !settings.AllowInferenceGeo},
		{path: "speed", enabled: !settings.AllowSpeed},
		{path: "store", enabled: settings.DisableStore},
		{path: "safety_identifier", enabled: !settings.AllowSafetyIdentifier},
		{path: "stream_options.include_obfuscation", enabled: !settings.AllowIncludeObfuscation},
	}
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.enabled && gjson.GetBytes(jsonData, candidate.path).Exists() {
			paths = append(paths, candidate.path)
		}
	}
	return paths
}

func paramOverridePolicyDispositions(info *RelayInfo) []relayconvert.RequestFieldDisposition {
	paramOverride := getParamOverrideMap(info)
	if len(paramOverride) == 0 {
		return nil
	}
	operations, ok := tryParseOperations(paramOverride)
	if !ok {
		dispositions := make([]relayconvert.RequestFieldDisposition, 0, len(paramOverride))
		for path := range paramOverride {
			if strings.TrimSpace(path) == "" {
				continue
			}
			dispositions = append(dispositions, requestPolicyDisposition(path, relayconvert.RequestFieldDispositionTranslate))
		}
		return dispositions
	}
	dispositions := make([]relayconvert.RequestFieldDisposition, 0, len(operations))
	for _, operation := range operations {
		path := operation.Path
		if path == "" {
			path = operation.To
		}
		if strings.TrimSpace(path) == "" {
			continue
		}
		action := relayconvert.RequestFieldDispositionTranslate
		if operation.Mode == "delete" || operation.Mode == "prune_objects" {
			action = relayconvert.RequestFieldDispositionDrop
		}
		disposition := requestPolicyDisposition(path, action)
		if strings.TrimSpace(operation.To) != "" && operation.To != path {
			disposition.DestinationPath = jsonPath(operation.To)
		}
		dispositions = append(dispositions, disposition)
	}
	return dispositions
}

func requestPolicyDisposition(path string, action relayconvert.RequestFieldDispositionAction) relayconvert.RequestFieldDisposition {
	return relayconvert.RequestFieldDisposition{
		Path:       jsonPath(path),
		Stage:      "channel_policy",
		Action:     action,
		ReasonCode: relayconvert.RequestFieldDispositionChannelPolicy,
	}
}

func jsonPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || strings.HasPrefix(path, "$") {
		return path
	}
	return "$." + path
}

func applyNativeRequiredAdaptation(sourceJSON, convertedJSON []byte, info *RelayInfo) ([]byte, error) {
	jsonData := sourceJSON
	if model := gjson.GetBytes(convertedJSON, "model"); model.Exists() {
		var err error
		jsonData, err = sjson.SetRawBytes(jsonData, "model", []byte(model.Raw))
		if err != nil {
			return nil, fmt.Errorf("apply mapped model: %w", err)
		}
	}
	if info == nil || info.ChannelSetting.SystemPrompt == "" {
		return jsonData, nil
	}

	paths := []string{}
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		paths = []string{"messages"}
	case types.RelayFormatClaude:
		paths = []string{"system"}
	case types.RelayFormatOpenAIResponses:
		paths = []string{"instructions"}
	case types.RelayFormatGemini:
		paths = []string{"systemInstruction"}
	}
	for _, path := range paths {
		value := gjson.GetBytes(convertedJSON, path)
		if !value.Exists() {
			continue
		}
		var err error
		jsonData, err = sjson.SetRawBytes(jsonData, path, []byte(value.Raw))
		if err != nil {
			return nil, fmt.Errorf("apply native policy field %s: %w", path, err)
		}
	}
	return jsonData, nil
}
