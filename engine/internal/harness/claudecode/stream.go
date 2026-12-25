package claudecode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/harness"
)

type streamEvent struct {
	Type    string  `json:"type"`
	Subtype string  `json:"subtype"`
	Model   string  `json:"model"`
	Result  string  `json:"result"`
	Parent  *string `json:"parent_tool_use_id"`
	Message struct {
		Model   string `json:"model"`
		Content []struct {
			Input map[string]any `json:"input"`
			Type  string         `json:"type"`
			Name  string         `json:"name"`
			Text  string         `json:"text"`
		} `json:"content"`
	} `json:"message"`
	Cost    float64 `json:"total_cost_usd"`
	Turns   int     `json:"num_turns"`
	IsError bool    `json:"is_error"`
}

// Parse decodes a stream-json transcript; malformed lines are skipped.
func Parse(raw []byte) *harness.Trace {
	t := &harness.Trace{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	lastText := ""
	for sc.Scan() {
		var ev streamEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "system":
			if ev.Subtype == "init" && ev.Model != "" {
				t.Model = ev.Model
			}
		case "assistant":
			if text := addAssistant(t, &ev); text != "" {
				lastText = text
			}
		case "result":
			t.Answer, t.Result, t.CostUSD, t.Turns, t.IsError = ev.Result, ev.Subtype, ev.Cost, ev.Turns, ev.IsError
		}
	}
	if t.Answer == "" {
		t.Answer = lastText
	}
	return t
}

// addAssistant records an assistant message's tool calls and returns its
// last main-loop text.
func addAssistant(t *harness.Trace, ev *streamEvent) string {
	sub := ev.Parent != nil && *ev.Parent != ""
	if t.Model == "" && ev.Message.Model != "" && !sub {
		t.Model = ev.Message.Model
	}
	text := ""
	for _, c := range ev.Message.Content {
		switch {
		case c.Type == "tool_use":
			t.Calls = append(t.Calls, neutralCall(c.Name, c.Input, sub))
		case c.Type == "text" && !sub:
			text = c.Text
		}
	}
	return text
}

// neutralCall names a call neutrally. Claude Code's own tools already have the
// neutral names and inputs; a Strata model tool arrives under its MCP name
// (`mcp__strata__strata_search`).
func neutralCall(name string, input map[string]any, sub bool) harness.Call {
	c := harness.Call{Name: name, Input: input, Sub: sub}
	if i := strings.LastIndex(name, "__strata_"); i >= 0 {
		c.Name, c.Native = name[i+len("__"):], name
	}
	return c
}
