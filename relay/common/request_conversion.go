package common

import (
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// GuessRelayFormatFromRequest moved to convmeta with the converters; the
// delegation keeps host callers unchanged.
func GuessRelayFormatFromRequest(req any) (types.RelayFormat, bool) {
	return convmeta.GuessRelayFormatFromRequest(req)
}

func AppendRequestConversionFromRequest(info *RelayInfo, req any) {
	if info == nil {
		return
	}
	format, ok := GuessRelayFormatFromRequest(req)
	if !ok {
		return
	}
	if attempt := info.CurrentRequestAttempt(); attempt != nil && attempt.TargetFormat != "" {
		return
	}
	if result, err := relayconvert.ConvertRequest(nil, info, format, req); err == nil {
		info.RecordRequestConversionResult(result)
		return
	}
	info.AppendRequestConversion(format)
	info.FinalRequestRelayFormat = format
	if attempt := info.CurrentRequestAttempt(); attempt != nil {
		attempt.TargetFormat = format
		attempt.FinalRequestFormat = format
		if format == info.RelayFormat {
			attempt.Mode = "native"
		} else {
			attempt.Mode = "convert"
		}
	}
}
