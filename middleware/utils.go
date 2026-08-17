package middleware

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
			"type":    "new_api_error",
			"code":    codeStr,
		},
	})
	c.Abort()
	logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", userId, message))
}

func abortWithProtocolMessage(c *gin.Context, statusCode int, message string, code types.ErrorCode) {
	apiErr := types.NewOpenAIError(
		fmt.Errorf("%s", message),
		code,
		statusCode,
		types.ErrOptionWithHideErrMsg(message),
	)
	apiErr.SetMessage(common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)))
	switch inferRelayFormatFromPath(c.Request.URL.Path) {
	case types.RelayFormatClaude:
		c.JSON(statusCode, gin.H{"type": "error", "error": apiErr.ToClaudeError()})
	case types.RelayFormatGemini:
		c.JSON(statusCode, gin.H{"error": apiErr.ToGeminiError()})
	default:
		c.JSON(statusCode, gin.H{"error": apiErr.ToOpenAIError()})
	}
	c.Abort()
	logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", c.GetInt("id"), message))
}

func inferRelayFormatFromPath(path string) types.RelayFormat {
	if strings.HasSuffix(path, "/messages") {
		return types.RelayFormatClaude
	}
	if strings.Contains(path, "/models/") || strings.Contains(path, "/engines/") {
		return types.RelayFormatGemini
	}
	return types.RelayFormatOpenAI
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": description,
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
