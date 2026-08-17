package common

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var ErrStreamTerminatedUnexpectedly = errors.New("upstream stream ended without a protocol terminal event")

type StreamEndReason string

const (
	StreamEndReasonNone        StreamEndReason = ""
	StreamEndReasonDone        StreamEndReason = "done"
	StreamEndReasonTimeout     StreamEndReason = "timeout"
	StreamEndReasonClientGone  StreamEndReason = "client_gone"
	StreamEndReasonScannerErr  StreamEndReason = "scanner_error"
	StreamEndReasonHandlerStop StreamEndReason = "handler_stop"
	StreamEndReasonEOF         StreamEndReason = "eof"
	StreamEndReasonPanic       StreamEndReason = "panic"
	StreamEndReasonPingFail    StreamEndReason = "ping_fail"
)

const maxStreamErrorEntries = 20

type StreamErrorEntry struct {
	Message   string
	Timestamp time.Time
}

type StreamStatus struct {
	EndReason              StreamEndReason
	EndError               error
	endOnce                sync.Once
	TerminalEvent          string
	TerminalFlushAttempted bool
	TerminalFlushSucceeded bool
	HandlerReturned        bool

	mu         sync.Mutex
	Errors     []StreamErrorEntry
	ErrorCount int
}

func (s *StreamStatus) RecordHandlerReturn() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.HandlerReturned = true
}

func (s *StreamStatus) RecordTerminalEvent(event string, flushErr error) {
	if s == nil || event == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TerminalEvent = event
	s.TerminalFlushAttempted = true
	s.TerminalFlushSucceeded = flushErr == nil
}

func (s *StreamStatus) RecordTerminalObserved(event string) {
	if s == nil || event == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TerminalEvent = event
}

func NewStreamStatus() *StreamStatus {
	return &StreamStatus{}
}

func (s *StreamStatus) SetEndReason(reason StreamEndReason, err error) {
	if s == nil {
		return
	}
	s.endOnce.Do(func() {
		s.EndReason = reason
		s.EndError = err
	})
}

func (s *StreamStatus) RecordError(msg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ErrorCount++
	if len(s.Errors) < maxStreamErrorEntries {
		s.Errors = append(s.Errors, StreamErrorEntry{
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}

func (s *StreamStatus) HasErrors() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount > 0
}

func (s *StreamStatus) TotalErrorCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount
}

func (s *StreamStatus) IsNormalEnd() bool {
	if s == nil {
		return true
	}
	return s.EndReason == StreamEndReasonDone ||
		s.EndReason == StreamEndReasonEOF ||
		s.EndReason == StreamEndReasonHandlerStop
}

// ValidateProtocolEnd distinguishes transport EOF from a protocol-complete
// stream. EOF alone is never sufficient for Agent protocols.
func (s *StreamStatus) ValidateProtocolEnd(requireTerminalEvent bool) error {
	if s == nil {
		return ErrStreamTerminatedUnexpectedly
	}
	if s.EndError != nil {
		return s.EndError
	}
	if requireTerminalEvent {
		s.mu.Lock()
		terminalEvent := s.TerminalEvent
		s.mu.Unlock()
		if terminalEvent == "" {
			return ErrStreamTerminatedUnexpectedly
		}
		return nil
	}
	if s.EndReason != StreamEndReasonDone {
		return ErrStreamTerminatedUnexpectedly
	}
	return nil
}

func (s *StreamStatus) Summary() string {
	if s == nil {
		return "StreamStatus<nil>"
	}
	b := &strings.Builder{}
	fmt.Fprintf(b, "reason=%s", s.EndReason)
	if s.EndError != nil {
		fmt.Fprintf(b, " end_error=%q", s.EndError.Error())
	}
	s.mu.Lock()
	if s.ErrorCount > 0 {
		fmt.Fprintf(b, " soft_errors=%d", s.ErrorCount)
	}
	s.mu.Unlock()
	return b.String()
}
