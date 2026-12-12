// Package usage reads the token usage that Claude Code and Codex record in their session logs and totals it per day.
package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Tokens is a breakdown of token usage.
type Tokens struct{ Input, CacheWrite, CacheRead, Output int64 }

// Total returns the sum of all token counts.
func (t Tokens) Total() int64 {
	return t.Input + t.CacheWrite + t.CacheRead + t.Output
}

// Add adds the corresponding token counts from o.
func (t *Tokens) Add(o Tokens) {
	t.Input += o.Input
	t.CacheWrite += o.CacheWrite
	t.CacheRead += o.CacheRead
	t.Output += o.Output
}

// Record is a token usage event from a session log.
type Record struct {
	Key     string // dedupe key; "" = never deduped
	Date    string // local date "2006-01-02"
	Unix    int64  // timestamp in Unix seconds
	Account string // set by the cache
	Tool    string // "claude" or "codex"
	Model   string
	Project string // filepath.Base of the session cwd; "" if unknown
	Session string
	Tokens
}

// ScanClaude reads usage records from one Claude session log.
func ScanClaude(path string, loc *time.Location) ([]Record, error) {
	var records []Record
	seen := make(map[string]bool)
	err := readLines(path, func(line []byte) {
		if !bytes.Contains(line, []byte(`"usage"`)) {
			return
		}
		var event struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Session   string `json:"sessionId"`
			CWD       string `json:"cwd"`
			RequestID string `json:"requestId"`
			Message   struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage struct {
					Input      int64 `json:"input_tokens"`
					CacheWrite int64 `json:"cache_creation_input_tokens"`
					CacheRead  int64 `json:"cache_read_input_tokens"`
					Output     int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &event) != nil || event.Type != "assistant" {
			return
		}
		var key string
		if event.Message.ID != "" || event.RequestID != "" {
			key = "claude:" + event.Message.ID + ":" + event.RequestID
		}
		u := event.Message.Usage
		records = appendRecord(records, seen, event.Timestamp, loc, Record{
			Key: key, Tool: "claude", Model: event.Message.Model,
			Project: projectName(event.CWD), Session: event.Session,
			Tokens: Tokens{Input: u.Input, CacheWrite: u.CacheWrite, CacheRead: u.CacheRead, Output: u.Output},
		})
	})
	return records, err
}

type codexUsage struct {
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Total      int64 `json:"total_tokens"`
}

func (u codexUsage) tokens() Tokens {
	return Tokens{
		Input: max(0, u.Input-u.CacheRead-u.CacheWrite), CacheWrite: u.CacheWrite,
		CacheRead: u.CacheRead, Output: u.Output,
	}
}

// ScanCodex reads usage records from one Codex session log.
func ScanCodex(path string, loc *time.Location) ([]Record, error) {
	var records, fallback []Record
	var session, project, model string
	var hasUsageRecords, hasPreviousTotal bool
	var previousTotal codexUsage
	seen := make(map[string]bool)
	err := readLines(path, func(line []byte) {
		if !bytes.Contains(line, []byte("token_usage_record")) &&
			!bytes.Contains(line, []byte("token_count")) &&
			!bytes.Contains(line, []byte("session_meta")) &&
			!bytes.Contains(line, []byte("turn_context")) {
			return
		}
		var event struct {
			Type      string          `json:"type"`
			Timestamp json.RawMessage `json:"timestamp"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &event) != nil {
			return
		}
		if event.Type == "token_usage_record" && !hasUsageRecords {
			hasUsageRecords = true
			fallback = nil
		}
		switch event.Type {
		case "session_meta", "turn_context":
			var meta struct {
				ID    string `json:"id"`
				CWD   string `json:"cwd"`
				Model string `json:"model"`
			}
			if json.Unmarshal(event.Payload, &meta) != nil {
				return
			}
			if meta.CWD != "" {
				project = projectName(meta.CWD)
			}
			if event.Type == "session_meta" {
				session = meta.ID
			} else if meta.Model != "" {
				model = meta.Model
			}
		case "token_usage_record":
			var payload struct {
				ResponseID string     `json:"response_id"`
				Model      string     `json:"model"`
				Usage      codexUsage `json:"usage"`
			}
			if json.Unmarshal(event.Payload, &payload) != nil {
				return
			}
			var key, timestamp string
			if payload.ResponseID != "" {
				key = "codex:" + payload.ResponseID
			}
			if payload.Model == "" {
				payload.Model = model
			}
			_ = json.Unmarshal(event.Timestamp, &timestamp)
			records = appendRecord(records, seen, timestamp, loc, Record{
				Key: key, Tool: "codex", Model: payload.Model, Project: project,
				Session: session, Tokens: payload.Usage.tokens(),
			})
		case "event_msg":
			if hasUsageRecords {
				return
			}
			var payload struct {
				Type string `json:"type"`
				Info *struct {
					Total codexUsage `json:"total_token_usage"`
					Last  codexUsage `json:"last_token_usage"`
				} `json:"info"`
			}
			if json.Unmarshal(event.Payload, &payload) != nil || payload.Type != "token_count" || payload.Info == nil {
				return
			}
			if hasPreviousTotal && payload.Info.Total == previousTotal {
				return
			}
			previousTotal, hasPreviousTotal = payload.Info.Total, true
			var timestamp string
			_ = json.Unmarshal(event.Timestamp, &timestamp)
			fallback = appendRecord(fallback, nil, timestamp, loc, Record{
				Tool: "codex", Model: model, Project: project, Session: session,
				Tokens: payload.Info.Last.tokens(),
			})
		}
	})
	if hasUsageRecords {
		return records, err
	}
	return fallback, err
}

func projectName(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Base(cwd)
}

func appendRecord(records []Record, seen map[string]bool, timestamp string, loc *time.Location, record Record) []Record {
	if record.Tokens == (Tokens{}) || (record.Key != "" && seen[record.Key]) {
		return records
	}
	ts, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return records
	}
	if record.Key != "" {
		seen[record.Key] = true
	}
	record.Date = ts.In(loc).Format("2006-01-02")
	record.Unix = ts.Unix()
	return append(records, record)
}

func readLines(path string, visit func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			visit(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
