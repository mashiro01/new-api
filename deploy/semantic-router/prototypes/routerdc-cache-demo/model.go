package main

import (
	"crypto/sha256"
	"fmt"
)

const (
	chunkBytes  = 24 * 1024
	vectorBytes = 768 * 4
)

type semanticItem struct {
	kind    string
	content string
}

type strategyMetrics struct {
	batches      int
	encodedUnits int
	encodedBytes int
	hits         int
	cacheEntries int
}

type demoState struct {
	virtualModel string
	turn         int
	items        []semanticItem
	full         strategyMetrics
	chunked      strategyMetrics
	stable       strategyMetrics
	chunkCache   map[[sha256.Size]byte]struct{}
	itemCache    map[[sha256.Size]byte]struct{}
}

func newDemoState() demoState {
	return demoState{
		virtualModel: "coding-auto",
		chunkCache:   make(map[[sha256.Size]byte]struct{}),
		itemCache:    make(map[[sha256.Size]byte]struct{}),
	}
}

func (state demoState) appendTurn(items ...semanticItem) demoState {
	state.turn++
	state.items = append(state.items, items...)
	view := renderSemanticView(state.items)

	state.full.batches++
	state.full.encodedUnits++
	state.full.encodedBytes += len(view)

	for start := 0; start < len(view); start += chunkBytes {
		end := min(start+chunkBytes, len(view))
		chunk := view[start:end]
		digest := sha256.Sum256([]byte(chunk))
		if _, ok := state.chunkCache[digest]; ok {
			state.chunked.hits++
			continue
		}
		state.chunkCache[digest] = struct{}{}
		state.chunked.batches++
		state.chunked.encodedUnits++
		state.chunked.encodedBytes += len(chunk)
	}
	state.chunked.cacheEntries = len(state.chunkCache)

	newItems := 0
	for _, item := range state.items {
		digest := sha256.Sum256([]byte(item.kind + "\x00" + item.content))
		if _, ok := state.itemCache[digest]; ok {
			state.stable.hits++
			continue
		}
		state.itemCache[digest] = struct{}{}
		state.stable.encodedUnits++
		state.stable.encodedBytes += len(item.kind) + len(item.content)
		newItems++
	}
	if newItems > 0 {
		state.stable.batches++
	}
	state.stable.cacheEntries = len(state.itemCache)
	return state
}

func renderSemanticView(items []semanticItem) string {
	view := ""
	for _, item := range items {
		view += fmt.Sprintf("%s: %s\n", item.kind, item.content)
	}
	return view
}

func repeatedContent(label string, bytes int) string {
	value := ""
	for len(value) < bytes {
		value += label + " "
	}
	return value[:bytes]
}

func savedPercent(baseline, actual int) float64 {
	if baseline == 0 {
		return 0
	}
	return float64(baseline-actual) * 100 / float64(baseline)
}
