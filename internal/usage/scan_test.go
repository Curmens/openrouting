package usage

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeLog(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanClaude(t *testing.T) {
	loc := time.FixedZone("EAT", 3*3600)
	const sample = `{"type":"assistant","timestamp":"2026-12-10T22:30:00.000Z","sessionId":"s1","cwd":"/Users/x/proj","requestId":"req_1","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":40}}}`
	path := writeLog(t,
		sample,
		strings.Replace(sample, `"output_tokens":40`, `"output_tokens":99`, 1),
		`{"type":"user","timestamp":"2026-12-10T22:30:00Z","message":{"usage":{"input_tokens":1}}}`,
		`{"type":"assistant","usage":`,
		`{"type":"assistant","timestamp":"bad","message":{"usage":{"output_tokens":1}}}`,
		`{"type":"assistant","timestamp":"2026-12-10T22:30:00Z","message":{"usage":{}}}`,
	)
	got, err := ScanClaude(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	want := []Record{{
		Key: "claude:msg_1:req_1", Date: "2026-12-11", Unix: 1796941800, Tool: "claude", Model: "claude-opus-5-5",
		Project: "proj", Session: "s1", Tokens: Tokens{Input: 10, CacheWrite: 200, CacheRead: 3000, Output: 40},
	}}
	if !slices.Equal(got, want) {
		t.Fatalf("records = %+v, want %+v", got, want)
	}
}

func TestScanCodexRecords(t *testing.T) {
	loc := time.FixedZone("EAT", 3*3600)
	path := writeLog(t,
		`{"type":"session_meta","payload":{"id":"sess-1","cwd":"/Users/x/old"}}`,
		`{"type":"turn_context","payload":{"cwd":"/Users/x/hrms","model":"gpt-6-luna"}}`,
		`{"timestamp":"2026-12-11T10:17:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":2},"last_token_usage":{"output_tokens":2}}}}`,
		`{"timestamp":"2026-12-11T10:18:05.868Z","type":"token_usage_record","payload":{"response_id":"resp_1","model":"gpt-6-other","usage":{"input_tokens":17577,"cached_input_tokens":10624,"output_tokens":138,"total_tokens":17715}}}`,
		`{"timestamp":"2026-12-11T10:18:06Z","type":"token_usage_record","payload":{"response_id":"resp_1","usage":{"output_tokens":999,"total_tokens":999}}}`,
		`{"timestamp":"2026-12-11T10:18:07Z","type":"token_usage_record","payload":{"response_id":"resp_2","usage":{"input_tokens":20,"cached_input_tokens":5,"cache_write_input_tokens":2,"output_tokens":3,"total_tokens":23}}}`,
	)
	got, err := ScanCodex(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	want := []Record{
		{Key: "codex:resp_1", Date: "2026-12-11", Unix: 1796984285, Tool: "codex", Model: "gpt-6-other", Project: "hrms", Session: "sess-1", Tokens: Tokens{Input: 6953, CacheRead: 10624, Output: 138}},
		{Key: "codex:resp_2", Date: "2026-12-11", Unix: 1796984287, Tool: "codex", Model: "gpt-6-luna", Project: "hrms", Session: "sess-1", Tokens: Tokens{Input: 13, CacheWrite: 2, CacheRead: 5, Output: 3}},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("records = %+v, want %+v", got, want)
	}
	for i, want := range []int64{17715, 23} {
		if total := got[i].Total(); total != want {
			t.Errorf("record %d total = %d, want %d", i, total, want)
		}
	}
}

func TestScanCodexTokenCount(t *testing.T) {
	loc := time.FixedZone("EAT", 3*3600)
	path := writeLog(t,
		`{"timestamp":"2026-12-10T22:30:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":8,"total_tokens":10},"last_token_usage":{"input_tokens":8,"cached_input_tokens":5,"output_tokens":2}}}}`,
		`{"timestamp":"2026-12-10T22:30:01Z","type":"event_msg","payload":{"type":"token_count","info":null}}`,
		`{"timestamp":"2026-12-10T22:30:02Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":10,"input_tokens":8},"last_token_usage":{"output_tokens":99}}}}`,
		`{"timestamp":"2026-12-10T22:30:03Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":12,"total_tokens":16},"last_token_usage":{"input_tokens":4,"output_tokens":2}}}}`,
	)
	got, err := ScanCodex(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	want := []Record{
		{Date: "2026-12-11", Unix: 1796941800, Tool: "codex", Tokens: Tokens{Input: 3, CacheRead: 5, Output: 2}},
		{Date: "2026-12-11", Unix: 1796941803, Tool: "codex", Tokens: Tokens{Input: 4, Output: 2}},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("records = %+v, want %+v", got, want)
	}
}

func TestScanMissingFile(t *testing.T) {
	loc := time.FixedZone("EAT", 3*3600)
	path := filepath.Join(t.TempDir(), "missing.jsonl")
	for _, tc := range []struct {
		name string
		scan func(string, *time.Location) ([]Record, error)
	}{{"claude", ScanClaude}, {"codex", ScanCodex}} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.scan(path, loc); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("error = %v, want os.ErrNotExist", err)
			}
		})
	}
}
