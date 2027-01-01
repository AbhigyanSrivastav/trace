package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
)

// said returns the agent's visible message before a tool call, or nothing when that is unclear.
// Transcript formats are not a stable interface, so unknown lines are skipped.
// shortcut: reads the last 2 MB, raise it if a single turn outgrows that before its edits.
func said(path, call string, subagent bool) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 2<<20 {
		f.Seek(-2<<20, io.SeekEnd)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	type block struct {
		Type, Text, ID string
		CallID         string `json:"call_id"`
		ToolUseID      string `json:"tool_use_id"`
		Role           string
		Content        json.RawMessage
	}
	text, open := "", map[string]string{}
	add := func(role string, raw json.RawMessage) {
		var blocks []block
		if json.Unmarshal(raw, &blocks) != nil {
			blocks = []block{{Type: "text"}} // Claude stores a typed prompt as a plain string.
		}
		for _, b := range blocks {
			switch {
			case b.Type == "tool_use":
				open[b.ID] = text
			case b.Type == "tool_result":
				if b.ToolUseID != call {
					delete(open, b.ToolUseID)
				}
			case role == "user":
				text = "" // A new prompt, so earlier messages explain earlier work.
			case role == "assistant" && strings.TrimSpace(b.Text) != "":
				text = strings.TrimSpace(b.Text)
			}
		}
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var row struct {
			Type    string
			IsMeta  bool
			Message struct {
				Role    string
				Content json.RawMessage
			}
			Payload json.RawMessage
		}
		if json.Unmarshal(line, &row) != nil || row.IsMeta {
			continue
		}
		switch row.Type {
		case "assistant", "user":
			add(row.Message.Role, row.Message.Content)
		case "response_item":
			var b block
			if json.Unmarshal(row.Payload, &b) != nil {
				continue
			}
			switch {
			case b.Type == "message":
				add(b.Role, b.Content)
			case strings.HasSuffix(b.Type, "_call"):
				open[b.CallID] = text
			case strings.HasSuffix(b.Type, "_call_output") && b.CallID != call:
				delete(open, b.CallID)
			}
		}
	}
	if s, ok := open[call]; ok {
		return s
	}
	// Codex can wrap a tool call in another one with its own id. One running call is unambiguous.
	if len(open) == 1 && !subagent && bytes.Contains(data, []byte(`"response_item"`)) {
		for _, s := range open {
			return s
		}
	}
	return ""
}

var pendingLine = regexp.MustCompile(`(?im)^[\s>*_#-]*pending[*_]*:[*_\s]*(.+)$`)

// pending returns what the agent itself marked as unfinished.
func pending(report string) string {
	if m := pendingLine.FindAllStringSubmatch(report, -1); m != nil {
		return strings.TrimSpace(m[len(m)-1][1])
	}
	return ""
}
