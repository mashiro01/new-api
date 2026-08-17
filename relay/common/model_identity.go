package common

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// ResponseModelName keeps an Auto channel's physical model private while
// leaving ordinary channel response behavior unchanged.
func ResponseModelName(c *gin.Context, info *RelayInfo, upstreamModel string) string {
	if c == nil || info == nil || info.OriginModelName == "" {
		return upstreamModel
	}
	if _, ok := common.GetContextKey(c, constant.ContextKeyAutoRoutePlan); ok {
		return info.OriginModelName
	}
	return upstreamModel
}
