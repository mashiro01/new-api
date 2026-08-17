package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetAutoRouteShadowLogMetadataFiltersAndTruncates(t *testing.T) {
	previousLogDB := LOG_DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	LOG_DB = db
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&Log{}))

	shadow := `{"admin_info":{"auto_route":{"virtual_model":"coding-auto","semantic_shadow":{"status":"accepted"}}}}`
	logs := []Log{
		{CreatedAt: 110, Type: LogTypeConsume, ModelName: "coding-auto", Other: shadow},
		{CreatedAt: 120, Type: LogTypeError, ModelName: "coding-auto", Other: shadow},
		{CreatedAt: 130, Type: LogTypeManage, ModelName: "coding-auto", Other: shadow},
		{CreatedAt: 90, Type: LogTypeConsume, ModelName: "coding-auto", Other: shadow},
		{CreatedAt: 140, Type: LogTypeConsume, ModelName: "other-auto", Other: shadow},
		{CreatedAt: 150, Type: LogTypeConsume, ModelName: "coding-auto", Other: `{}`},
	}
	require.NoError(t, db.Create(&logs).Error)

	records, truncated, err := GetAutoRouteShadowLogMetadata(context.Background(), 100, 200, "coding-auto", 10)
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.Len(t, records, 2)
	assert.Equal(t, LogTypeError, records[0].Type)

	records, truncated, err = GetAutoRouteShadowLogMetadata(context.Background(), 100, 200, "coding-auto", 1)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, records, 1)
}
