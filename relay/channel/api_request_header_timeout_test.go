package channel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestResponseHeaderDeadlineCancelsBlockedRoundTrip(t *testing.T) {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream.invalid/v1", nil)
	require.NoError(t, err)
	deadline := newResponseHeaderDeadline(request, 10*time.Millisecond)
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}

	_, err = client.Do(deadline.Request())

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestResponseHeaderDeadlineStopsAtHeadersAndCancelsWhenBodyCloses(t *testing.T) {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream.invalid/v1", nil)
	require.NoError(t, err)
	deadline := newResponseHeaderDeadline(request, time.Hour)
	deadline.HeadersReceived()
	select {
	case <-deadline.Request().Context().Done():
		t.Fatal("header receipt must not cancel stream body context")
	default:
	}
	body := &cancelOnCloseReadCloser{ReadCloser: io.NopCloser(strings.NewReader("stream")), cancel: deadline.Cancel}
	require.NoError(t, body.Close())
	assert.ErrorIs(t, deadline.Request().Context().Err(), context.Canceled)
}
