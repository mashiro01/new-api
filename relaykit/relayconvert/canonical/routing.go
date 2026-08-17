package canonical

import (
	"fmt"
	"math"
	"strings"
)

type RoutingViews struct {
	Schema       string            `json:"schema"`
	Revision     string            `json:"revision"`
	Task         TaskView          `json:"task"`
	History      []Turn            `json:"history,omitempty"`
	Current      *Turn             `json:"current,omitempty"`
	Capabilities CapabilityView    `json:"capabilities"`
	ToolState    []ToolObservation `json:"tool_state,omitempty"`
}

// CurrentTaskView is the semantic query used to rank already-eligible model
// profiles. Complete history remains in RoutingViews as lower-weight context.
type CurrentTaskView struct {
	Task       TaskView         `json:"task"`
	Current    *Turn            `json:"current,omitempty"`
	LatestTool *ToolObservation `json:"latest_tool,omitempty"`
}

type CapabilityView struct {
	Tools    []RoutingToolDefinition `json:"tools,omitempty"`
	Thinking ThinkingIntent          `json:"thinking,omitempty"`
}

type RoutingToolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type TaskView struct {
	Instructions []Part `json:"instructions,omitempty"`
	Initial      *Turn  `json:"initial,omitempty"`
}

type ToolObservation struct {
	CallID   string `json:"call_id"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Tests    string `json:"tests,omitempty"`
	Compile  string `json:"compile,omitempty"`
}

func (s State) RoutingViews() (RoutingViews, error) {
	if err := s.Validate(); err != nil {
		return RoutingViews{}, err
	}
	views := RoutingViews{Schema: s.SchemaVersion, Revision: s.Revision,
		Capabilities: CapabilityView{Thinking: s.Thinking}}
	for _, tool := range s.Tools {
		views.Capabilities.Tools = append(views.Capabilities.Tools, RoutingToolDefinition{
			Name: tool.Name, Description: tool.Description,
		})
	}
	for _, instruction := range s.Instructions {
		instruction.Raw = nil
		views.Task.Instructions = append(views.Task.Instructions, instruction)
	}
	firstUser := -1
	for index, turn := range s.Turns {
		if turn.Role == "user" {
			firstUser = index
			break
		}
	}
	if firstUser >= 0 {
		initial := portableRoutingTurn(s.Turns[firstUser])
		views.Task.Initial = &initial
	}
	if len(s.Turns) > 0 && firstUser != len(s.Turns)-1 {
		current := portableRoutingTurn(s.Turns[len(s.Turns)-1])
		views.Current = &current
	}
	for index, turn := range s.Turns {
		if index == firstUser || index == len(s.Turns)-1 {
			continue
		}
		views.History = append(views.History, portableRoutingTurn(turn))
	}
	for _, turn := range s.Turns {
		for _, part := range turn.Parts {
			if part.Kind == PartToolResult {
				views.ToolState = append(views.ToolState, toolObservation(part))
			}
		}
	}
	return views, nil
}

func (v RoutingViews) CurrentTaskView() CurrentTaskView {
	view := CurrentTaskView{Task: v.Task, Current: v.Current}
	if len(v.ToolState) > 0 {
		latest := v.ToolState[len(v.ToolState)-1]
		view.LatestTool = &latest
	}
	return view
}

func portableRoutingTurn(turn Turn) Turn {
	portable := Turn{Role: turn.Role, Parts: make([]Part, 0, len(turn.Parts))}
	for _, part := range turn.Parts {
		part.Raw = nil
		if part.Kind == PartUsage {
			continue
		}
		portable.Parts = append(portable.Parts, part)
	}
	return portable
}

func toolObservation(part Part) ToolObservation {
	observation := ToolObservation{CallID: part.CallID, Status: "completed"}
	result, ok := part.Result.(map[string]any)
	if !ok {
		text := strings.ToLower(fmt.Sprint(part.Result))
		switch {
		case strings.Contains(text, "timeout") || strings.Contains(text, "timed out"):
			observation.Status = "timeout"
		case strings.Contains(text, "error") || strings.Contains(text, "failed"):
			observation.Status = "failed"
		}
		return observation
	}
	if timeout, _ := result["timeout"].(bool); timeout {
		observation.Status = "timeout"
	} else if success, exists := result["success"].(bool); exists && !success {
		observation.Status = "failed"
	} else if result["error"] != nil {
		observation.Status = "failed"
	}
	if exitCode, ok := numericInt(result["exit_code"]); ok {
		observation.ExitCode = &exitCode
		if exitCode != 0 && observation.Status == "completed" {
			observation.Status = "failed"
		}
	}
	observation.Tests = firstString(result, "tests", "test_result")
	observation.Compile = firstString(result, "compile", "build_result")
	return observation
}

func numericInt(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || number > float64(math.MaxInt) || number < float64(math.MinInt) || math.Trunc(number) != number {
			return 0, false
		}
		return int(number), true
	default:
		return 0, false
	}
}
