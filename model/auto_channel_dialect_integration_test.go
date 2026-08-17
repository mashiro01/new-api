//go:build integration

package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAutoChannelDialectPersistence(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
	}{
		{name: "sqlite", dsn: filepath.Join(t.TempDir(), "auto-channel.db")},
		{name: "mysql", dsn: os.Getenv("TEST_AUTO_MYSQL_DSN")},
		{name: "postgres", dsn: os.Getenv("TEST_AUTO_POSTGRES_DSN")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.dsn == "" {
				t.Skipf("set TEST_AUTO_%s_DSN to run this dialect", strings.ToUpper(tt.name))
			}
			db := openAutoDialectTestDB(t, tt.name, tt.dsn)
			previousDB := DB
			DB = db
			channelTable := "auto_channel_dialect_channels"
			logTable := "auto_channel_dialect_logs"
			require.NoError(t, db.Migrator().DropTable(&AutoCandidateCertification{}, &AutoCandidateContextCapacity{}))
			require.NoError(t, db.Table(channelTable).AutoMigrate(&Channel{}))
			require.NoError(t, db.Table(logTable).AutoMigrate(&Log{}))
			require.NoError(t, db.AutoMigrate(&AutoCandidateCertification{}, &AutoCandidateContextCapacity{}))
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(
					channelTable, logTable, &AutoCandidateCertification{}, &AutoCandidateContextCapacity{},
				))
				DB = previousDB
			})

			channel := Channel{
				Type:   constant.ChannelTypeAuto,
				Key:    "",
				Name:   "dialect-auto",
				Status: 1,
				Models: "coding-auto",
				Group:  "default",
			}
			channel.SetOtherSettings(dto.ChannelOtherSettings{Auto: &dto.AutoChannelConfig{
				DefaultCandidate: "primary",
				Contract: &dto.AutoVirtualModelContract{
					ContextWindowTokens: 100_000,
					MaxOutputTokens:     10_000,
					DefaultThinkingMode: dto.AutoThinkingModeDisabled,
				},
				Router: &dto.AutoRouterTarget{ChannelID: 8, Model: "vsr-auto", TargetProtocol: dto.AutoTargetOpenAIChat},
				Candidates: []dto.AutoChannelCandidate{{
					ID:                "primary",
					ChannelID:         7,
					Model:             "physical-model",
					TargetProtocol:    dto.AutoTargetResponses,
					ManagedSession:    true,
					ZeroDataRetention: true,
				}},
			}})
			require.NoError(t, db.Table(channelTable).Create(&channel).Error)

			var stored Channel
			require.NoError(t, db.Table(channelTable).First(&stored, channel.Id).Error)
			require.NoError(t, stored.ValidateSettings())
			settings := stored.GetOtherSettings()
			require.NotNil(t, settings.Auto)
			assert.Equal(t, "primary", settings.Auto.DefaultCandidate)
			require.Len(t, settings.Auto.Candidates, 1)
			assert.Equal(t, dto.AutoTargetResponses, settings.Auto.Candidates[0].TargetProtocol)

			logEntry := Log{
				Type:             LogTypeConsume,
				ModelName:        "coding-auto",
				Quota:            12,
				PromptTokens:     10,
				CompletionTokens: 2,
				RequestId:        "dialect-request-1",
				Group:            "default",
				Other:            `{"admin_info":{"auto_route":{"virtual_model":"coding-auto"},"usage_billing_path":"billing-usage-test"}}`,
			}
			require.NoError(t, db.Table(logTable).Create(&logEntry).Error)

			var storedLog Log
			require.NoError(t, db.Table(logTable).Where("request_id = ?", logEntry.RequestId).First(&storedLog).Error)
			assert.Equal(t, "coding-auto", storedLog.ModelName)
			assert.Equal(t, 12, storedLog.Quota)
			assert.Equal(t, 10, storedLog.PromptTokens)
			assert.Equal(t, 2, storedLog.CompletionTokens)
			assert.NotEmpty(t, storedLog.Other)

			identity := strings.Repeat("a", 64)
			revision := strings.Repeat("b", 64)
			certification := autoCandidateCertificationFixture("dialect-probe-1", identity, revision, 21, 3)
			certification.ChannelId = 7
			certification.PhysicalModel = "physical-model"
			require.NoError(t, CreateAutoCandidateCertification(context.Background(), &certification))
			require.NoError(t, CreateAutoCandidateCertification(context.Background(), &certification))

			latest := certification
			latest.Id = 0
			latest.ProbeId = "dialect-probe-2"
			latest.Status = AutoCandidateCertificationIneligible
			latest.ErrorCode = "tools_probe_failed"
			latest.CheckedAt++
			latest.ExpiresAt++
			require.NoError(t, CreateAutoCandidateCertification(context.Background(), &latest))

			target := AutoCandidateCertificationTarget{IdentityHash: identity, RevisionHash: revision}
			certifications, err := GetLatestAutoCandidateCertifications(context.Background(), []AutoCandidateCertificationTarget{target})
			require.NoError(t, err)
			require.Len(t, certifications, 1)
			assert.Equal(t, latest.Id, certifications[target].Id)
			assert.Equal(t, AutoCandidateCertificationIneligible, certifications[target].Status)

			var certificationCount int64
			require.NoError(t, db.Model(&AutoCandidateCertification{}).Count(&certificationCount).Error)
			assert.Equal(t, int64(2), certificationCount)

			capacityIdentity := strings.Repeat("c", 64)
			capacityRevision := strings.Repeat("d", 64)
			capacity := AutoCandidateContextCapacity{
				ProbeId: "dialect-capacity-1", IdentityHash: capacityIdentity, RevisionHash: capacityRevision,
				ChannelId: 7, PhysicalModel: "physical-model", TargetProtocol: dto.AutoTargetResponses,
				CapabilityRevision: strings.Repeat("e", 64), ExecutionRevision: strings.Repeat("f", 64),
				CapacityProbeRevision: "capacity-v1", ClaimedContextTokens: 100_000,
				ProbeTargetTokens: 4_096, VerifiedContextTokens: 4_096,
				VerificationLevel: AutoCandidateContextVerificationLowerBound,
				EvidenceHash:      strings.Repeat("1", 64), CheckedAt: 100, ExpiresAt: 200,
			}
			require.NoError(t, CreateAutoCandidateContextCapacity(context.Background(), &capacity))
			require.NoError(t, CreateAutoCandidateContextCapacity(context.Background(), &capacity))
			newerCapacity := capacity
			newerCapacity.Id = 0
			newerCapacity.ProbeId = "dialect-capacity-2"
			newerCapacity.VerifiedContextTokens = 8_192
			newerCapacity.ProbeTargetTokens = 8_192
			newerCapacity.CheckedAt++
			newerCapacity.ExpiresAt++
			require.NoError(t, CreateAutoCandidateContextCapacity(context.Background(), &newerCapacity))

			capacityTarget := AutoCandidateContextCapacityTarget{
				IdentityHash: capacityIdentity, RevisionHash: capacityRevision,
			}
			capacities, err := GetLatestAutoCandidateContextCapacities(
				context.Background(), []AutoCandidateContextCapacityTarget{capacityTarget},
			)
			require.NoError(t, err)
			require.Len(t, capacities, 1)
			assert.Equal(t, newerCapacity.Id, capacities[capacityTarget].Id)
			assert.Equal(t, int64(8_192), capacities[capacityTarget].VerifiedContextTokens)
		})
	}
}

func openAutoDialectTestDB(t *testing.T, dialect string, dsn string) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open(dsn)
	case "mysql":
		dialector = mysql.Open(dsn)
	case "postgres":
		dialector = postgres.Open(dsn)
	default:
		t.Fatalf("unsupported test dialect %q", dialect)
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	return db
}
