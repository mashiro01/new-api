package model

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestEvidenceProjectsBillingSupplierAndUsageByRequestID(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "request-evidence.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&BillingLedger{}, &SupplierRequestAttempt{}, &BillingLogOutbox{}))

	require.NoError(t, db.Create(&BillingLedger{
		RequestId: "request-one", UserId: 1, TokenId: 2, FundingSource: BillingFundingWallet,
		ActualQuota: 700, Status: BillingLedgerStatusSettled,
	}).Error)
	require.NoError(t, db.Create(&SupplierRequestAttempt{
		RequestId: "request-one", AttemptIndex: 0, CandidateId: "private-candidate", ChannelId: 10,
		PhysicalModel: "private-model", Status: SupplierAttemptStatusSucceeded, WasDispatched: true,
		PromptTokens: 100, CacheReadTokens: 40, ReconciledCostMicros: 25, Currency: "USD",
		ReconciliationStatus: SupplierReconciliationMatched, ReconciledAt: 123,
	}).Error)
	require.NoError(t, db.Create(&BillingLogOutbox{
		EventKey: "request-one:consume", RequestId: "request-one", Payload: `{"request_id":"request-one"}`,
		Status: BillingLogOutboxStatusPending,
	}).Error)
	require.NoError(t, db.Create(&BillingLogOutbox{
		EventKey: "request-one:invalid", RequestId: "request-one", Payload: `{"request_id":"invalid"}`,
		Status: "invalid",
	}).Error)

	billing, err := GetBillingRequestEvidence(context.Background(), []string{"", "request-one", "request-one"})
	require.NoError(t, err)
	require.Len(t, billing, 1)
	assert.Equal(t, int64(700), billing[0].ActualQuota)
	assert.Equal(t, BillingLedgerStatusSettled, billing[0].Status)

	supplier, err := GetSupplierRequestEvidence(context.Background(), []string{"request-one"})
	require.NoError(t, err)
	require.Len(t, supplier, 1)
	assert.Equal(t, int64(40), supplier[0].CacheReadTokens)
	assert.Equal(t, int64(25), supplier[0].ReconciledCostMicros)
	assert.Equal(t, int64(123), supplier[0].ReconciledAt)

	usage, err := GetBillingLogUsageEvidence(context.Background(), []string{"request-one"})
	require.NoError(t, err)
	require.Len(t, usage, 1)
	assert.JSONEq(t, `{"request_id":"request-one"}`, usage[0].Payload)
	assert.Equal(t, BillingLogOutboxStatusPending, usage[0].Status)
}

func TestGetRequestEvidenceReturnsEmptyForInvalidIDs(t *testing.T) {
	db := openBillingLedgerSQLite(t, filepath.Join(t.TempDir(), "request-evidence-empty.db"))
	installBillingLedgerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&BillingLedger{}, &SupplierRequestAttempt{}, &BillingLogOutbox{}))

	billing, err := GetBillingRequestEvidence(context.Background(), []string{"", " ", strings.Repeat("x", 65)})
	require.NoError(t, err)
	assert.Empty(t, billing)
	supplier, err := GetSupplierRequestEvidence(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, supplier)
	usage, err := GetBillingLogUsageEvidence(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, usage)
}
