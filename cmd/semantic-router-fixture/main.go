package main

import (
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type fixtureRequest struct {
	Model     string `json:"model"`
	MaxTokens *int   `json:"max_tokens"`
}

type fixtureResponse struct {
	ID      string          `json:"id"`
	Object  string          `json:"object"`
	Model   string          `json:"model"`
	Choices []fixtureChoice `json:"choices"`
	Usage   fixtureUsage    `json:"usage"`
}

type fixtureChoice struct {
	Index        int            `json:"index"`
	Message      fixtureMessage `json:"message"`
	FinishReason string         `json:"finish_reason"`
}

type fixtureMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type fixtureUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func main() {
	listenAddress := flag.String("listen", "127.0.0.1:18056", "loopback listen address")
	flag.Parse()
	if !strings.HasPrefix(*listenAddress, "127.0.0.1:") && !strings.HasPrefix(*listenAddress, "[::1]:") {
		panic("fixture must bind to a loopback address")
	}

	server := &http.Server{Addr: *listenAddress, Handler: newFixtureHandler()}
	fmt.Printf("semantic router fixture listening on %s\n", *listenAddress)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		panic(err)
	}
}

func newFixtureHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ready", func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Fixture-Only", "true")
		writer.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(writer http.ResponseWriter, request *http.Request) {
		var payload fixtureRequest
		if err := common.DecodeJson(request.Body, &payload); err != nil || strings.TrimSpace(payload.Model) == "" ||
			payload.MaxTokens == nil || *payload.MaxTokens < 1 {
			http.Error(writer, "invalid fixture request", http.StatusBadRequest)
			return
		}

		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Fixture-Only", "true")
		response := fixtureResponse{
			ID: "fixture", Object: "chat.completion", Model: payload.Model,
			Choices: []fixtureChoice{{
				Index: 0, Message: fixtureMessage{Role: "assistant", Content: "ok"}, FinishReason: "stop",
			}},
			Usage: fixtureUsage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
		}
		encoded, err := common.Marshal(response)
		if err != nil {
			http.Error(writer, "encoding fixture response", http.StatusInternalServerError)
			return
		}
		_, _ = writer.Write(encoded)
	})
	return mux
}
