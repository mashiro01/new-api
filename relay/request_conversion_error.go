package relay

import (
	"errors"
	"net/http"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func newAPIErrorFromRequestConversion(info *relaycommon.RelayInfo, err error) *types.NewAPIError {
	var failure *relayconvert.ConversionFailure
	if errors.As(err, &failure) {
		info.RecordRequestConversionFailure(failure)
	}
	if failure != nil && failure.Scope == relayconvert.ConversionFailureScopeRequest {
		return types.NewOpenAIError(
			err,
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithHideErrMsg("invalid request"),
		)
	}
	if failure != nil && failure.Scope == relayconvert.ConversionFailureScopeRoute {
		return types.NewOpenAIError(
			err,
			types.ErrorCodeNoCompatibleChannel,
			http.StatusServiceUnavailable,
			types.ErrOptionWithHideErrMsg("no compatible channel is available for this request"),
		)
	}
	return types.NewOpenAIError(
		err,
		types.ErrorCodeConvertRequestFailed,
		http.StatusInternalServerError,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithHideErrMsg("request conversion failed due to an internal gateway error"),
	)
}
