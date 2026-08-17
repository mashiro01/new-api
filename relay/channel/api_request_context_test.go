package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDoRequestCancelsUpstreamWhenClientDisconnects(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstreamStarted := make(chan struct{})
	upstreamCanceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		close(upstreamStarted)
		<-request.Context().Done()
		close(upstreamCanceled)
	}))
	t.Cleanup(upstream.Close)

	clientContext, disconnectClient := context.WithCancel(context.Background())
	t.Cleanup(disconnectClient)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(clientContext)

	upstreamRequest, err := http.NewRequest(http.MethodPost, upstream.URL, nil)
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() {
		response, requestErr := doRequest(c, upstreamRequest, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}})
		if response != nil {
			_ = response.Body.Close()
		}
		result <- requestErr
	}()

	select {
	case <-upstreamStarted:
	case <-time.After(time.Second):
		t.Fatal("upstream request did not start")
	}
	disconnectClient()

	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream request was not canceled after client disconnect")
	}
	select {
	case requestErr := <-result:
		require.Error(t, requestErr)
	case <-time.After(time.Second):
		t.Fatal("relay request did not return after client disconnect")
	}
}
