package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestGetAutoRouteShadowStatsRejectsInvalidWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name  string
		query string
	}{
		{name: "invalid start", query: "?start_timestamp=nope&end_timestamp=100"},
		{name: "invalid end", query: "?start_timestamp=100&end_timestamp=nope"},
		{name: "reversed", query: "?start_timestamp=200&end_timestamp=100"},
		{name: "over seven days", query: "?start_timestamp=100&end_timestamp=604901"},
		{name: "long model", query: "?start_timestamp=100&end_timestamp=200&model_name=" + strings.Repeat("m", 257)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log/auto_route/stat"+test.query, nil)

			GetAutoRouteShadowStats(ctx)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
		})
	}
}
