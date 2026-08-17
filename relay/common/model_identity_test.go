package common

import (
	"testing"

	rootcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestResponseModelNameHidesAutoRouteTarget(t *testing.T) {
	t.Parallel()
	ctx, _ := gin.CreateTestContext(nil)
	info := &RelayInfo{OriginModelName: "coding-auto"}

	assert.Equal(t, "physical-model", ResponseModelName(ctx, info, "physical-model"))
	rootcommon.SetContextKey(ctx, constant.ContextKeyAutoRoutePlan, struct{}{})
	assert.Equal(t, "coding-auto", ResponseModelName(ctx, info, "physical-model"))
}
