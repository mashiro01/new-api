package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLangfuseExportsAutoRouteViaOTLP(t *testing.T) {
	type receivedRequest struct {
		path    string
		auth    string
		version string
	}
	received := make(chan receivedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received <- receivedRequest{
			path: request.URL.Path, auth: request.Header.Get("Authorization"),
			version: request.Header.Get("x-langfuse-ingestion-version"),
		}
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	t.Setenv("LANGFUSE_BASE_URL", server.URL)
	t.Setenv("LANGFUSE_PUBLIC_KEY", "pk-test")
	t.Setenv("LANGFUSE_SECRET_KEY", "sk-test")

	shutdown, enabled, err := InitLangfuse(context.Background())
	require.NoError(t, err)
	require.True(t, enabled)
	RecordAutoRoute(context.Background(), AutoRouteTrace{
		RequestID: "req-1", VirtualModel: "coding-auto", GatewayOutcome: "succeeded",
		RequirementsJSON: `{}`, AttemptsJSON: `[]`, Duration: time.Millisecond,
	})
	require.NoError(t, shutdown(context.Background()))

	select {
	case request := <-received:
		assert.Equal(t, langfuseTracePath, request.path)
		assert.Equal(t, "Basic cGstdGVzdDpzay10ZXN0", request.auth)
		assert.Equal(t, "4", request.version)
	case <-time.After(time.Second):
		t.Fatal("Langfuse OTLP request was not received")
	}
}

func TestInitLangfuseRequiresBothCredentials(t *testing.T) {
	t.Setenv("LANGFUSE_PUBLIC_KEY", "pk-test")
	t.Setenv("LANGFUSE_SECRET_KEY", "")

	shutdown, enabled, err := InitLangfuse(context.Background())

	require.Error(t, err)
	assert.Nil(t, shutdown)
	assert.False(t, enabled)
}

func TestInitLangfuseIsDisabledWithoutCredentials(t *testing.T) {
	t.Setenv("LANGFUSE_PUBLIC_KEY", "")
	t.Setenv("LANGFUSE_SECRET_KEY", "")

	shutdown, enabled, err := InitLangfuse(context.Background())

	require.NoError(t, err)
	require.NotNil(t, shutdown)
	assert.False(t, enabled)
	require.NoError(t, shutdown(context.Background()))
}
