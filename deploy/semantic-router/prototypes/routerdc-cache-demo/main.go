package main

import (
	"bufio"
	"fmt"
	"os"
)

var scenario = [][]semanticItem{
	{
		{kind: "system", content: repeatedContent("virtual model contract and tool schemas", 6*1024)},
		{kind: "user", content: repeatedContent("inspect this repository task", 1024)},
	},
	{
		{kind: "assistant_tool_call", content: repeatedContent("list_files", 512)},
		{kind: "tool_result", content: repeatedContent("workspace file names", 1024)},
	},
	{
		{kind: "assistant_tool_calls", content: repeatedContent("parallel read_file calls", 1024)},
		{kind: "tool_results", content: repeatedContent("source file contents", 7*1024)},
	},
	{
		{kind: "assistant_tool_call", content: repeatedContent("write_file patch", 3*1024)},
		{kind: "tool_result", content: repeatedContent("write completed", 512)},
	},
	{
		{kind: "assistant_tool_call", content: repeatedContent("run_tests", 512)},
		{kind: "tool_result", content: repeatedContent("tests passed", 1024)},
	},
}

func main() {
	state := newDemoState()
	reader := bufio.NewReader(os.Stdin)
	for {
		render(state)
		input, _ := reader.ReadString('\n')
		switch firstByte(input) {
		case 'n':
			if state.turn < len(scenario) {
				state = state.appendTurn(scenario[state.turn]...)
			}
		case 'l':
			state = state.appendTurn(semanticItem{
				kind: "tool_result", content: repeatedContent("large tool output", 32*1024),
			})
		case 'a':
			for state.turn < len(scenario) {
				state = state.appendTurn(scenario[state.turn]...)
			}
		case 'r':
			state = newDemoState()
		case 'q':
			return
		}
	}
}

func render(state demoState) {
	fmt.Print("\033[2J\033[H")
	viewBytes := len(renderSemanticView(state.items))
	fmt.Printf("\033[1mPROTOTYPE — RouterDC cache work model\033[0m\n\n")
	fmt.Printf("\033[1mPublic virtual model\033[0m  %s\n", state.virtualModel)
	fmt.Printf("\033[1mPhysical identity\033[0m     hidden / not modeled\n")
	fmt.Printf("\033[1mTurns\033[0m                 %d\n", state.turn)
	fmt.Printf("\033[1mCurrent semantic view\033[0m %d bytes\n\n", viewBytes)

	printMetrics("Full view each turn", state.full, state.full.encodedBytes)
	printMetrics("Current 24 KiB chunks", state.chunked, state.full.encodedBytes)
	printMetrics("Stable items + batch", state.stable, state.full.encodedBytes)

	fmt.Printf("\033[2mVector cache memory: chunks %.1f MiB, stable items %.1f MiB\033[0m\n",
		float64(state.chunked.cacheEntries*vectorBytes)/(1024*1024),
		float64(state.stable.cacheEntries*vectorBytes)/(1024*1024))
	fmt.Printf("\033[2mStable-item aggregation changes RouterDC semantics; real shadow evaluation decides quality.\033[0m\n\n")
	fmt.Print("[n] next normal turn  [l] append 32 KiB tool output  [a] run scenario  [r] reset  [q] quit\n")
}

func printMetrics(name string, metrics strategyMetrics, baseline int) {
	fmt.Printf("\033[1m%-24s\033[0m batches=%-3d encoded=%-8d bytes units=%-3d hits=%-3d saved=%5.1f%%\n",
		name, metrics.batches, metrics.encodedBytes, metrics.encodedUnits, metrics.hits,
		savedPercent(baseline, metrics.encodedBytes))
}

func firstByte(value string) byte {
	if value == "" {
		return 0
	}
	return value[0]
}
