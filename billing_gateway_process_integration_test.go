//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingGatewayProcessKillKeepsDispatchedRequestFailClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process kill contract uses Unix process semantics")
	}
	testDir := t.TempDir()
	binary := filepath.Join(testDir, "new-api-gateway")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags=integration", "-o", binary, ".")
	build.Env = append(os.Environ(), "GOWORK=off")
	buildOutput, err := build.CombinedOutput()
	require.NoError(t, err, string(buildOutput))

	upstreamReached := make(chan struct{}, 1)
	upstreamRelease := make(chan struct{})
	upstream := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case upstreamReached <- struct{}{}:
		default:
		}
		<-upstreamRelease
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-test","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	})}
	upstreamListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = upstream.Serve(upstreamListener) }()
	t.Cleanup(func() {
		close(upstreamRelease)
		_ = upstream.Shutdown(context.Background())
	})

	dbPath := filepath.Join(testDir, "gateway.db")
	port := reserveGatewayTestPort(t)
	gatewayURL := "http://127.0.0.1:" + port
	startGateway := func() *exec.Cmd {
		cmd := exec.Command(binary)
		cmd.Env = append(os.Environ(),
			"PORT="+port,
			"SQLITE_PATH="+dbPath,
			"SQL_DSN=",
			"LOG_SQL_DSN=",
			"REDIS_CONN_STRING=",
			"SESSION_SECRET=billing-gateway-process-test-secret",
			"BILLING_LEDGER_ENABLED=true",
			"BATCH_UPDATE_ENABLED=false",
			"MEMORY_CACHE_ENABLED=false",
			"NODE_TYPE=master",
			"GIN_MODE=release",
			"SHUTDOWN_TIMEOUT_SECONDS=1",
		)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		require.NoError(t, cmd.Start())
		require.NoError(t, waitForGateway(t.Context(), gatewayURL+"/api/status"))
		return cmd
	}
	stopGateway := func(cmd *exec.Cmd, kill bool) {
		if kill {
			require.NoError(t, cmd.Process.Kill())
		} else {
			require.NoError(t, cmd.Process.Signal(os.Interrupt))
		}
		_ = cmd.Wait()
	}

	// First boot performs the exact production migrations.
	first := startGateway()
	stopGateway(first, false)
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	user := model.User{Username: "gateway-e2e", Password: "unused-password", DisplayName: "gateway-e2e", Status: common.UserStatusEnabled, Group: "default", AffCode: "gateway-e2e", Quota: 1_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gatewaye2etoken", Name: "gateway-e2e", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1_000, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	baseURL := "http://" + upstreamListener.Addr().String()
	priority := int64(0)
	weight := uint(1)
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "test-upstream-key", Status: common.ChannelStatusEnabled, Name: "gateway-e2e", BaseURL: &baseURL, Models: "gpt-3.5-turbo", Group: "default", Priority: &priority, Weight: &weight}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-3.5-turbo", ChannelId: channel.Id, Enabled: true, Priority: &priority, Weight: weight}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "performance_setting.monitor_enabled", Value: "false"}).Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	gateway := startGateway()
	requestDone := make(chan error, 1)
	go func() {
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodPost, gatewayURL+"/v1/chat/completions",
			bytes.NewBufferString(`{"model":"gpt-3.5-turbo","messages":[{"role":"user","content":"hello"}]}`))
		if reqErr != nil {
			requestDone <- reqErr
			return
		}
		req.Header.Set("Authorization", "Bearer sk-gatewaye2etoken")
		req.Header.Set("Content-Type", "application/json")
		resp, reqErr := http.DefaultClient.Do(req)
		if resp != nil {
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if reqErr == nil && readErr != nil {
				reqErr = readErr
			}
			if reqErr == nil && resp.StatusCode != http.StatusOK {
				reqErr = fmt.Errorf("gateway returned %d: %s", resp.StatusCode, body)
			}
		}
		requestDone <- reqErr
	}()
	select {
	case <-upstreamReached:
	case requestErr := <-requestDone:
		stopGateway(gateway, true)
		require.NoError(t, requestErr)
	case <-time.After(20 * time.Second):
		stopGateway(gateway, true)
		t.Fatal("gateway did not dispatch the request to the upstream")
	}

	db, err = gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	var ledger model.BillingLedger
	require.NoError(t, db.Order("id DESC").First(&ledger).Error)
	assert.Equal(t, model.BillingLedgerStatusDispatched, ledger.Status)
	assert.Positive(t, ledger.FundingReserved)
	stopGateway(gateway, true)
	<-requestDone

	// A real restart runs recovery, but dispatched means upstream outcome is
	// unknown, so the gateway must neither refund nor resend it.
	restarted := startGateway()
	defer stopGateway(restarted, false)
	require.NoError(t, db.Where("id = ?", ledger.Id).First(&ledger).Error)
	assert.Equal(t, model.BillingLedgerStatusDispatched, ledger.Status)
	var persistedUser model.User
	require.NoError(t, db.First(&persistedUser, user.Id).Error)
	assert.Equal(t, 1_000-int(ledger.FundingReserved), persistedUser.Quota)
}

func reserveGatewayTestPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return fmt.Sprintf("%d", port)
}

func waitForGateway(ctx context.Context, url string) error {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			resp, requestErr := http.DefaultClient.Do(req)
			if requestErr == nil {
				_ = resp.Body.Close()
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("gateway did not become ready: %s", url)
}
