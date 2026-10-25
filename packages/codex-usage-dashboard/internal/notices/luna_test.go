package notices

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func workerTestPost(id, text string, published time.Time) feedPost {
	return feedPost{ID: id, Text: text, PublishedAt: published.UTC()}
}

func workerTestUpcoming(post feedPost) analysisResult {
	return analysisResult{Classification: "upcoming_confirmed", Summary: "Codex quota reset announced", Timing: "Within the stated window", Audience: "Audience unspecified", Evidence: []analysisEvidence{{PostID: post.ID, Quote: post.Text}}, RelatedIDs: []string{}}
}

func TestValidateAnalysisEvidenceAndDates(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	post := workerTestPost("2113838156193894447", "We will reset Codex quota tomorrow for Pro users.", now.Add(-time.Hour))
	for _, test := range []struct {
		name   string
		mutate func(*analysisResult)
		valid  bool
	}{
		{"valid", func(*analysisResult) {}, true},
		{"invented quote", func(r *analysisResult) { r.Evidence[0].Quote = "reset all Codex users now" }, false},
		{"invented source", func(r *analysisResult) { r.Evidence[0].PostID = "2113838156193894448" }, false},
		{"no current evidence", func(r *analysisResult) { r.Evidence = []analysisEvidence{} }, false},
		{"expiry past", func(r *analysisResult) { r.ExpiresAt = workerTime(now.Add(-time.Minute)) }, false},
		{"expiry too long", func(r *analysisResult) { r.ExpiresAt = workerTime(now.Add(73 * time.Hour)) }, false},
		{"invented timezone", func(r *analysisResult) { r.ResetAt = workerTime(now.Add(time.Hour)); r.ExpiresAt = r.ResetAt }, false},
		{"oversized summary", func(r *analysisResult) { r.Summary = strings.Repeat("a", 181) }, false},
		{"unknown classification", func(r *analysisResult) { r.Classification = "reset" }, false},
		{"upcoming cannot retire", func(r *analysisResult) { r.RelatedIDs = []string{post.ID} }, false},
		{"missing arrays", func(r *analysisResult) { r.RelatedIDs = nil }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := workerTestUpcoming(post)
			test.mutate(&result)
			err := validateAnalysis(post, result, now)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v error=%v", test.valid, err)
			}
		})
	}
	post.Text = "We will reset Codex quota at 15:00 UTC today."
	result := workerTestUpcoming(post)
	result.ResetAt = workerTime(now.Add(3 * time.Hour))
	result.ExpiresAt = result.ResetAt
	if err := validateAnalysis(post, result, now); err != nil {
		t.Fatal(err)
	}
}

func TestGenericReplyRequiresVerifiedCodexResetContext(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	post := workerTestPost("2113838156193894447", "Tomorrow", now)
	result := workerTestUpcoming(post)
	if validateAnalysis(post, result, now) == nil {
		t.Fatal("generic reply became eligible without context")
	}
	parent := workerTestPost("2113838156193894440", "We will reset Codex quota for Pro users.", now.Add(-time.Hour))
	post.Reply = true
	post.ParentID = parent.ID
	post.Context = []feedPost{parent}
	result.Evidence = append(result.Evidence, analysisEvidence{PostID: parent.ID, Quote: parent.Text})
	if err := validateAnalysis(post, result, now); err != nil {
		t.Fatal(err)
	}
	result.Classification = "cancelled"
	result.RelatedIDs = []string{parent.ID}
	if err := validateAnalysis(post, result, now); err != nil {
		t.Fatal(err)
	}
	result.RelatedIDs = []string{"2113838156193894000"}
	if validateAnalysis(post, result, now) == nil {
		t.Fatal("unrelated cancellation accepted")
	}
}

func TestEvidenceExcerptRetainsVerifiedPostContext(t *testing.T) {
	now := time.Now().UTC()
	post := workerTestPost("2113838156193894447", "For Codex Pro accounts: "+strings.Repeat("details ", 50)+"we will reset quota tomorrow.", now)
	result := workerTestUpcoming(post)
	result.Evidence[0].Quote = "we will reset quota tomorrow."
	if err := validateAnalysis(post, result, now); err != nil {
		t.Fatal(err)
	}
	post.Text = "For an unrelated product: we will reset quota tomorrow."
	if validateAnalysis(post, result, now) == nil {
		t.Fatal("scope was invented outside the supporting post")
	}
}

func TestPastDeadlineFinishesAsIneligibleWithoutRetiringNotices(t *testing.T) {
	published := time.Date(2026, 10, 23, 4, 47, 34, 0, time.UTC)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	post := workerTestPost("2113492502355562875", "Landing tomorrow before 10am PST together with a small ship.", published)
	result := workerTestUpcoming(post)
	result.ExpiresAt = workerTime(time.Date(2026, 10, 24, 18, 0, 0, 0, time.UTC))
	result.ResetAt = result.ExpiresAt
	result = excludePastAnnouncement(post, result, now)
	if result.Classification != "uncertain" || result.ExpiresAt != nil || result.ResetAt != nil || len(result.RelatedIDs) != 0 {
		t.Fatalf("past deadline remained actionable: %+v", result)
	}
	if err := validateAnalysis(post, result, now); err != nil {
		t.Fatal(err)
	}
}

func TestStrictWorkerJSON(t *testing.T) {
	for _, value := range []string{`{"classification":"not_reset","classification":"cancelled"}`, `{"classification":"not_reset","Classification":"cancelled"}`, `{"Evidence":[]}`, `{"evidence":[{"postId":"1234567890","PostId":"1234567891"}]}`, `{"unknown":1}`, `{} {}`, `{"evidence":[{"quote":"a","quote":"b"}]}`} {
		var result analysisResult
		if decodeWorkerJSON([]byte(value), &result) == nil {
			t.Fatalf("accepted %s", value)
		}
	}
}

func TestClassifierRejectsToolsAndIncompleteTurns(t *testing.T) {
	good := `{"type":"thread.started"}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message"}}` + "\n" + `{"type":"turn.completed"}`
	if err := validateClassifierEvents([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"command_execution", "mcp_tool_call", "web_search", "file_change", "todo_list"} {
		bad := `{"type":"item.started","item":{"type":"` + item + `"}}` + "\n" + good
		if validateClassifierEvents([]byte(bad)) == nil {
			t.Fatalf("accepted tool %s", item)
		}
	}
	for _, value := range []string{"", `{"type":"turn.failed"}`, `not json`} {
		if validateClassifierEvents([]byte(value)) == nil {
			t.Fatal("accepted incomplete events")
		}
	}
}

func TestLunaInvocationIsIsolatedAndBounded(t *testing.T) {
	args := strings.Join(lunaArguments("/tmp/classify", "/tmp/schema", "/tmp/result", "/tmp/instructions"), " ")
	for _, expected := range []string{"--model gpt-6-luna", "--sandbox read-only", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--no-daemon", "--output-schema /tmp/schema", "--disable shell_tool", "--disable hooks", "--disable plugins", "--disable apps", "--disable multi_agent", "tools.update_plan={enabled=false}", "web_search=\"disabled\"", "project_doc_max_bytes=0"} {
		if !strings.Contains(args, expected) {
			t.Fatalf("missing %s", expected)
		}
	}
	t.Setenv("OPENAI_API_KEY", "test-value-never-pass")
	t.Setenv("CODEX_HOME", "/existing/account/.codex")
	t.Setenv("T3_ACP_MCP_NODE", "unexpected-hook")
	env := strings.Join(classifierEnvironment("/tmp/fixed"), "\n")
	if strings.Contains(env, "test-value-never-pass") || strings.Contains(env, "unexpected-hook") || !strings.Contains(env, "CODEX_HOME=/existing/account/.codex") {
		t.Fatal("classifier environment did not isolate authentication and hooks")
	}
	b := &boundedOutput{limit: 3}
	n, err := b.Write([]byte("abcdef"))
	if n != 6 || err != nil || b.String() != "abc" || !b.overflow {
		t.Fatal("output bound failed")
	}
	b = &boundedOutput{limit: 3}
	_, err = io.Copy(b, struct{ io.Reader }{strings.NewReader(strings.Repeat("x", 1<<20))})
	if err != nil || b.Len() != 3 || !b.overflow {
		t.Fatal("io.Copy bypassed output bound")
	}
}

func TestLunaExecWithFakeCLI(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("shell fixture unavailable")
	}
	now := time.Now().UTC()
	post := workerTestPost("2113838156193894447", "We will reset Codex quota tomorrow.", now)
	result := workerTestUpcoming(post)
	data, _ := json.Marshal(result)
	for _, test := range []struct {
		name, events string
		valid        bool
	}{
		{"structured result", `{"type":"turn.completed"}`, true},
		{"tool event", `{"type":"item.completed","item":{"type":"command_execution"}}` + "\n" + `{"type":"turn.completed"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "fake-codex")
			script := "#!/bin/sh\nif [ \"$2\" = debug ]; then printf '%s' '{\"models\":[{\"slug\":\"gpt-6-luna\"}]}'; exit; fi\nwhile [ \"$#\" -gt 0 ]; do\n if [ \"$1\" = --output-last-message ]; then shift; output=$1; fi\n shift\ndone\nprintf '%s' '" + string(data) + "' > \"$output\"\nprintf '%s\\n' '" + test.events + "'\n"
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			_, err := (lunaAnalyzer{bin: bin, timeout: time.Second}).analyze(context.Background(), post)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v error=%v", test.valid, err)
			}
		})
	}
}

func TestPacificDeadlineAnchorsPublicationInSourceTimezone(t *testing.T) {
	published := time.Date(2026, 10, 23, 4, 47, 34, 0, time.UTC)
	root := workerTestPost("2113492187770175603", "Day 18/ Decisions API is GA, OpenResponses joined the Linux Foundation, we shipped some performance improvements and Uber is going all-in on codex & work. But yes… that’s a reset!", time.Date(2026, 10, 23, 4, 46, 19, 0, time.UTC))
	reply := workerTestPost("2113492502355562875", "Landing tomorrow before 10am PST together with a small ship.", published)
	reply.Reply = true
	reply.ParentID = root.ID
	reply.Context = []feedPost{root}
	deadline, ok := postDeadline(reply)
	want := time.Date(2026, 10, 23, 18, 0, 0, 0, time.UTC)
	if !ok || !deadline.Equal(want) {
		t.Fatalf("deadline=%s expected=%s", deadline, want)
	}
	result := workerTestUpcoming(reply)
	result.Evidence = append(result.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
	result.Timing = "Tomorrow before 10am PST"
	result.ExpiresAt = workerTime(time.Date(2026, 10, 24, 18, 0, 0, 0, time.UTC))
	if validateAnalysis(reply, result, published) == nil {
		t.Fatal("accepted expiry beyond Pacific-anchored deadline")
	}
	result.ExpiresAt = &deadline
	if err := validateAnalysis(reply, result, published); err != nil {
		t.Fatal(err)
	}
	if validateAnalysis(reply, result, time.Date(2026, 10, 24, 16, 35, 0, 0, time.UTC)) == nil {
		t.Fatal("expired Pacific announcement became upcoming")
	}
}

func TestRestrictedLunaCatalogRemovesBundledTools(t *testing.T) {
	data, err := restrictedLunaCatalog([]byte(`{"models":[{"slug":"other"},{"slug":"gpt-6-luna","shell_type":"unified_exec","apply_patch_tool_type":"freeform","experimental_supported_tools":["clock"],"tool_mode":"code_mode_only","model_messages":{"persistent_instructions":"use tools"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Models []map[string]any `json:"models"`
	}
	_ = json.Unmarshal(data, &catalog)
	if len(catalog.Models) != 1 {
		t.Fatal("unexpected model catalog")
	}
	model := catalog.Models[0]
	if model["shell_type"] != "disabled" || model["tool_mode"] != "none" || model["apply_patch_tool_type"] != nil || model["model_messages"] != nil || model["base_instructions"] != classificationPolicy || len(model["experimental_supported_tools"].([]any)) != 0 {
		t.Fatal("bundled tools not disabled")
	}
}

// Explicit opt-in runs only local CLI startup/config validation. A deliberately
// absent schema makes the CLI exit before any inference/auth request.
func TestPinnedCLIStartup(t *testing.T) {
	bin := os.Getenv("RESET_NOTICE_CODEX_BIN")
	if bin == "" {
		t.Skip("set RESET_NOTICE_CODEX_BIN for pinned CLI startup validation")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	l := lunaAnalyzer{bin: bin, timeout: 15 * time.Second}
	if err := l.writeRestrictedCatalog(ctx, dir); err != nil {
		t.Fatal(err)
	}
	instructions := filepath.Join(dir, "instructions.txt")
	if err := os.WriteFile(instructions, []byte(classificationPolicy), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin, lunaArguments(dir, filepath.Join(dir, "deliberately-absent-schema"), filepath.Join(dir, "output"), instructions)...)
	cmd.Env = classifierEnvironment(dir)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("startup validation only")
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "Failed to read output schema file") {
		t.Fatalf("pinned CLI rejected classifier arguments before schema validation: %s", output)
	}
}

// Opt-in integration fixture: exactly one OAuth-backed Luna classification.
// Keep it separate from normal tests and local startup validation.
func TestLunaLivePacificFixture(t *testing.T) {
	bin := os.Getenv("RESET_NOTICE_LIVE_CODEX_BIN")
	if bin == "" {
		t.Skip("live inference is explicitly opt-in")
	}
	published := time.Date(2026, 10, 23, 4, 47, 34, 0, time.UTC)
	root := workerTestPost("2113492187770175603", "Day 18/ Decisions API is GA, OpenResponses joined the Linux Foundation, we shipped some performance improvements and Uber is going all-in on codex & work. But yes… that’s a reset!", time.Date(2026, 10, 23, 4, 46, 19, 0, time.UTC))
	reply := workerTestPost("2113492502355562875", "Landing tomorrow before 10am PST together with a small ship.", published)
	reply.Reply = true
	reply.ParentID = root.ID
	reply.Context = []feedPost{root}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result, err := (lunaAnalyzer{bin: bin, timeout: 90 * time.Second}).analyze(ctx, reply)
	if err != nil {
		t.Fatalf("%v (classification=%q evidence=%+v related=%v)", err, result.Classification, result.Evidence, result.RelatedIDs)
	}
	if result.Classification != "completed" && result.Classification != "uncertain" {
		t.Fatalf("expired Pacific fixture misclassified as %s", result.Classification)
	}
	t.Logf("expired verified Pacific thread classified %s", result.Classification)
}
