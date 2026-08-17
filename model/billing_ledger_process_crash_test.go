package model

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingLedgerSurvivesProcessKill(t *testing.T) {
	tests := []struct {
		name          string
		dispatched    bool
		wantRecovered int
		wantStatus    string
		wantQuota     int
	}{
		{name: "pre-dispatch reservation is recovered", wantRecovered: 1, wantStatus: BillingLedgerStatusRefunded, wantQuota: 1_000},
		{name: "dispatched reservation remains unresolved", dispatched: true, wantStatus: BillingLedgerStatusDispatched, wantQuota: 900},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			previousDB := DB
			previousType := common.MainDatabaseType()
			dsn := filepath.Join(t.TempDir(), "billing-ledger-process.db")
			command := exec.Command(os.Args[0], "-test.run=^TestBillingLedgerProcessKillHelper$", "-test.v")
			command.Env = append(os.Environ(),
				"BILLING_LEDGER_PROCESS_HELPER=1",
				"BILLING_LEDGER_PROCESS_DSN="+dsn,
				fmt.Sprintf("BILLING_LEDGER_PROCESS_DISPATCHED=%t", test.dispatched),
			)
			stdout, err := command.StdoutPipe()
			require.NoError(t, err)
			command.Stderr = os.Stderr
			require.NoError(t, command.Start())
			t.Cleanup(func() {
				if command.ProcessState == nil || !command.ProcessState.Exited() {
					_ = command.Process.Kill()
				}
			})

			scanner := bufio.NewScanner(stdout)
			ready := false
			for scanner.Scan() {
				if scanner.Text() == "billing-ledger-ready" {
					ready = true
					break
				}
			}
			require.True(t, ready, "helper exited before committing the reservation")
			require.NoError(t, command.Process.Kill())
			require.Error(t, command.Wait())

			db := openBillingLedgerSQLite(t, dsn)
			DB = db
			common.SetMainDatabaseType(common.DatabaseTypeSQLite)
			t.Cleanup(func() {
				sqlDB, err := db.DB()
				if assert.NoError(t, err) {
					assert.NoError(t, sqlDB.Close())
				}
				DB = previousDB
				common.SetMainDatabaseType(previousType)
			})
			require.NoError(t, db.Model(&BillingLedger{}).
				Where("request_id = ?", "process-kill").
				UpdateColumn("updated_at", int64(10)).Error)
			recovered, err := RecoverStaleBillingReservations(10, 10)
			require.NoError(t, err)
			assert.Equal(t, test.wantRecovered, recovered)

			var ledger BillingLedger
			require.NoError(t, db.Where("request_id = ?", "process-kill").First(&ledger).Error)
			assert.Equal(t, test.wantStatus, ledger.Status)
			var user User
			require.NoError(t, db.First(&user, ledger.UserId).Error)
			assert.Equal(t, test.wantQuota, user.Quota)
			var token Token
			require.NoError(t, db.First(&token, ledger.TokenId).Error)
			assert.Equal(t, test.wantQuota, token.RemainQuota)
		})
	}
}

func TestBillingLedgerProcessKillHelper(t *testing.T) {
	if os.Getenv("BILLING_LEDGER_PROCESS_HELPER") != "1" {
		t.Skip("subprocess helper")
	}
	dsn := os.Getenv("BILLING_LEDGER_PROCESS_DSN")
	require.NotEmpty(t, dsn)
	db := openBillingLedgerSQLite(t, dsn)
	DB = db
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &UserSubscription{}, &BillingLedger{}))
	user, token := seedBillingLedgerWallet(t, db, 1_000)
	_, err := CreateBillingReservation(BillingReserveParams{
		RequestId: "process-kill", UserId: user.Id, TokenId: token.Id,
		FundingSource: BillingFundingWallet, Amount: 100,
	})
	require.NoError(t, err)
	if os.Getenv("BILLING_LEDGER_PROCESS_DISPATCHED") == "true" {
		require.NoError(t, MarkBillingLedgerDispatched("process-kill"))
	}
	fmt.Println("billing-ledger-ready")
	<-make(chan struct{})
}
