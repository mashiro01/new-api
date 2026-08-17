package service

import (
	"fmt"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/canonical"
)

func AdvanceCanonicalExecution(info *relaycommon.RelayInfo, status canonical.ExecutionStatus) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	if info.CanonicalExecutionError != "" {
		return fmt.Errorf("canonical execution stream transition: %s", info.CanonicalExecutionError)
	}
	if err := info.CanonicalExecution.Advance(status); err != nil {
		return fmt.Errorf("advance canonical execution to %s: %w", status, err)
	}
	return nil
}

func FinishCanonicalExecution(info *relaycommon.RelayInfo, succeeded, outputStarted bool) error {
	if info == nil || info.CanonicalExecution.ResponseID == "" {
		return nil
	}
	status := canonical.StatusFailed
	if succeeded {
		status = canonical.StatusCompleted
	} else if outputStarted {
		status = canonical.StatusIncomplete
	}
	return AdvanceCanonicalExecution(info, status)
}
