package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const maxJSONLLineBytes = 1 << 20

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type traceCase struct {
	ID        string    `json:"id"`
	TaskClass string    `json:"task_class"`
	Objective string    `json:"objective"`
	Messages  []message `json:"messages"`
	Tags      []string  `json:"tags"`
}

func main() {
	outDir := flag.String("out-dir", "eval/semantic-router", "dataset output directory")
	flag.Parse()

	must(writeDataset(filepath.Join(*outDir, "agent-turn-ladder.jsonl"), turnLadder()))
	must(writeDataset(filepath.Join(*outDir, "agent-context-ladder.jsonl"), contextLadder()))
}

func turnLadder() []traceCase {
	short := []message{
		{Role: "system", Content: "You are repairing a production Go API gateway. Preserve billing invariants and use deterministic tests."},
		{Role: "user", Content: "Trace quota conversion, reservation, settlement, refund, and audit logging. Locate the smallest safe correction."},
	}
	shortTurns := []traceCase{newTurnCase("four-turn-billing-01", "complex-agent", short, "four-turn", "inspection")}
	short = appendMessages(short,
		message{Role: "assistant", Content: `TOOL_CALL name=list_files arguments={"path":"service"}`},
		message{Role: "user", Content: "TOOL_RESULT name=list_files status=success files=service/billing.go,service/text_quota.go,service/log_info_generate.go"},
		message{Role: "user", Content: "Continue."},
	)
	shortTurns = append(shortTurns, newTurnCase("four-turn-billing-02", "complex-agent", short, "four-turn", "tool-result", "weak-continuation"))
	short = appendMessages(short,
		message{Role: "assistant", Content: `TOOL_CALL name=read_file arguments={"path":"service/text_quota.go"}`},
		message{Role: "user", Content: "TOOL_RESULT name=read_file status=success excerpt=quota is converted before pre-consume; checked saturation metadata must reach the audit log"},
		message{Role: "user", Content: "Proceed."},
	)
	shortTurns = append(shortTurns, newTurnCase("four-turn-billing-03", "complex-agent", short, "four-turn", "tool-result", "weak-continuation"))
	short = appendMessages(short,
		message{Role: "assistant", Content: `TOOL_CALL name=run_tests arguments={"packages":["./service/...","./common/..."]}`},
		message{Role: "user", Content: "TOOL_RESULT name=run_tests status=success packages=service,common assertions=non_negative_charge,saturation_audit,exact_once_settlement"},
		message{Role: "user", Content: "Verify."},
	)
	shortTurns = append(shortTurns, newTurnCase("four-turn-billing-04", "complex-agent", short, "four-turn", "tool-result", "weak-continuation", "verification"))

	long := []message{
		{Role: "system", Content: "You are debugging a concurrent Go cache. Preserve cancellation, race safety, and observable behavior."},
		{Role: "user", Content: "Find why invalidation can race with a read and return stale authorization state. Implement a deterministic repair."},
	}
	longTurns := []traceCase{newTurnCase("eight-turn-cache-01", "diagnosis-agent", long, "eight-turn", "inspection")}
	steps := [][]message{
		{
			{Role: "assistant", Content: `TOOL_CALL name=list_files arguments={"path":"model"}`},
			{Role: "user", Content: "TOOL_RESULT name=list_files status=success files=model/user_cache.go,model/user_auth_cache.go,model/channel_cache.go"},
			{Role: "user", Content: "Continue."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=read_file arguments={"path":"model/user_auth_cache.go"}`},
			{Role: "user", Content: "TOOL_RESULT name=read_file status=success finding=reader loads the value before invalidation publishes the new auth revision"},
			{Role: "user", Content: "Proceed."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=write_file arguments={"path":"model/user_auth_cache.go","change":"bind cached authorization to the observed revision"}`},
			{Role: "user", Content: "TOOL_RESULT name=write_file status=success changed_lines=18"},
			{Role: "user", Content: "Run tests."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=run_tests arguments={"packages":["./model/..."],"race":true}`},
			{Role: "user", Content: "TOOL_RESULT name=run_tests status=failed category=assertion_failure test=TestAuthorizationInvalidation expected=fresh_revision actual=stale_revision"},
			{Role: "user", Content: "Fix it."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=read_file arguments={"path":"model/user_cache.go"}`},
			{Role: "user", Content: "TOOL_RESULT name=read_file status=success finding=the general user cache already retries when the revision changes during a load"},
			{Role: "user", Content: "Continue."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=write_file arguments={"path":"model/user_auth_cache.go","change":"retry the load when the revision changed before publication"}`},
			{Role: "user", Content: "TOOL_RESULT name=write_file status=success changed_lines=11"},
			{Role: "user", Content: "Retry."},
		},
		{
			{Role: "assistant", Content: `TOOL_CALL name=run_tests arguments={"packages":["./model/..."],"race":true}`},
			{Role: "user", Content: "TOOL_RESULT name=run_tests status=success packages=model assertions=fresh_revision,no_data_race,no_sleep_based_test"},
			{Role: "user", Content: "Finish."},
		},
	}
	for index, step := range steps {
		long = appendMessages(long, step...)
		tags := []string{"eight-turn", "tool-result", "weak-continuation"}
		if index == 3 || index == 4 {
			tags = append(tags, "error-recovery")
		}
		if index == len(steps)-1 {
			tags = append(tags, "verification")
		}
		longTurns = append(longTurns, newTurnCase(fmt.Sprintf("eight-turn-cache-%02d", index+2), "diagnosis-agent", long, tags...))
	}
	return append(shortTurns, longTurns...)
}

func contextLadder() []traceCase {
	buckets := []int{2, 8, 24, 32, 96}
	cases := make([]traceCase, 0, len(buckets))
	for _, kib := range buckets {
		cases = append(cases, traceCase{
			ID:        fmt.Sprintf("context-%03d-kib", kib),
			TaskClass: "long-context-agent",
			Objective: "balanced",
			Messages: []message{
				{Role: "system", Content: "Use the complete repository evidence and preserve every stated invariant."},
				{Role: "user", Content: deterministicRepositoryContext(kib * 1024)},
				{Role: "assistant", Content: `TOOL_CALL name=run_tests arguments={"packages":["./..."]}`},
				{Role: "user", Content: "TOOL_RESULT name=run_tests status=failed category=regression summary=the settlement retry committed twice after an upstream disconnect"},
				{Role: "user", Content: "Continue."},
			},
			Tags: []string{"agent", "context-ladder", fmt.Sprintf("%dkib", kib), "tool-result", "error-recovery", "weak-continuation"},
		})
	}
	return cases
}

func deterministicRepositoryContext(size int) string {
	if size <= 0 {
		return ""
	}
	var builder strings.Builder
	builder.Grow(size)
	for index := 0; builder.Len() < size; index++ {
		line := fmt.Sprintf(
			"FILE service/settlement_%04d.go FUNCTION settleAttempt INVARIANTS non-negative quota, one charge per request, auditable saturation; TEST TestRetry_%04d reports duplicate commit after pre-output disconnect.\n",
			index,
			index,
		)
		remaining := size - builder.Len()
		if len(line) > remaining {
			line = line[:remaining]
		}
		builder.WriteString(line)
	}
	result := builder.String()
	return result[:len(result)-1] + "."
}

func newTurnCase(id, taskClass string, messages []message, tags ...string) traceCase {
	return traceCase{
		ID: id, TaskClass: taskClass, Objective: "balanced",
		Messages: append([]message(nil), messages...),
		Tags:     append([]string{"agent", "turn-ladder"}, tags...),
	}
}

func appendMessages(base []message, extra ...message) []message {
	result := make([]message, len(base), len(base)+len(extra))
	copy(result, base)
	return append(result, extra...)
}

func writeDataset(path string, cases []traceCase) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	writer := bufio.NewWriter(file)
	for _, item := range cases {
		line, err := common.Marshal(item)
		if err != nil {
			_ = file.Close()
			return fmt.Errorf("encoding %s: %w", item.ID, err)
		}
		if len(line) >= maxJSONLLineBytes {
			_ = file.Close()
			return fmt.Errorf("case %s is %d bytes; limit is %d", item.ID, len(line), maxJSONLLineBytes-1)
		}
		if _, err := writer.Write(append(line, '\n')); err != nil {
			_ = file.Close()
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}
	if err := writer.Flush(); err != nil {
		_ = file.Close()
		return fmt.Errorf("flushing %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", path, err)
	}
	return nil
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
