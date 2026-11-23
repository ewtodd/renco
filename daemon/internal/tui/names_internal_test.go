package tui

import (
	"strings"
	"testing"
	"time"
)

// Stored sessions carry calls under the tools' old names and arguments; their
// rows read as sensibly as the new ones.
func TestToolRowsUnderOldAndNewNames(t *testing.T) {
	for _, c := range []struct{ name, args, summary, icon string }{
		{"Bash", `{"command":"go test ./...","description":"Run the tests"}`, "go test ./...", "$"},
		{"terminal", `{"command":"go test ./..."}`, "go test ./...", "$"},
		{"Read", `{"file_path":"/src/a.go"}`, "/src/a.go", "→"},
		{"read_file", `{"path":"/src/a.go"}`, "/src/a.go", "→"},
		{"Edit", `{"file_path":"a.go","old_string":"x","new_string":"y"}`, "a.go", "←"},
		{"patch", `{"path":"a.go","old_string":"x","new_string":"y"}`, "a.go", "←"},
		{"Write", `{"file_path":"b.txt","content":"z"}`, "b.txt", "←"},
		{"write_file", `{"path":"b.txt","content":"z"}`, "b.txt", "←"},
		{"Grep", `{"pattern":"func main"}`, "func main", "✱"},
		{"Glob", `{"pattern":"**/*.go"}`, "**/*.go", "✱"},
		{"search_files", `{"pattern":"func main","target":"content"}`, "func main", "✱"},
		{"BashOutput", `{"bash_id":"bash_ab12"}`, "bash_ab12", "$"},
		{"KillShell", `{"shell_id":"bash_ab12"}`, "kill bash_ab12", "$"},
		{"AskUserQuestion", `{"questions":[{"question":"Which one?"},{"question":"And?"}]}`, "Which one? (+1 more)", "→"},
		{"clarify", `{"question":"Which one?"}`, "Which one?", "→"},
		{"WebFetch", `{"url":"https://example.com","prompt":"p"}`, "https://example.com", "%"},
		{"WebSearch", `{"query":"go modules"}`, "go modules", "◈"},
		{"TodoWrite", `{"todos":[]}`, `{"todos":[]}`, "☰"},
		{"todo", `{"todos":[]}`, `{"todos":[]}`, "☰"},
	} {
		if got := toolSummary(c.name, c.args); got != c.summary {
			t.Errorf("%s summary = %q, want %q", c.name, got, c.summary)
		}
		if got := toolIcon(c.name); got != c.icon {
			t.Errorf("%s icon = %q, want %q", c.name, got, c.icon)
		}
	}
	for name, args := range map[string]string{
		"Task": `{"subagent_type":"Explore","description":"Find it","run_in_background":true}`,
		"task": `{"subagent_type":"explore","description":"Find it","background":true}`,
	} {
		if got := toolSummary(name, args); got != "Explore Task (background) — Find it" {
			t.Errorf("%s row = %q", name, got)
		}
	}
	if got := toolSummary("Task", `{"subagent_type":"general-purpose","description":"Do it"}`); got != "General-Purpose Task — Do it" {
		t.Errorf("general-purpose row = %q", got)
	}
	if !isTask("task") || !isTask("Task") || !isTodo("todo") || !isTodo("TodoWrite") || isTask("TodoWrite") {
		t.Error("isTask and isTodo")
	}
}

// The sidebar reads a TodoWrite result and a todo one stored before it alike.
func TestTheSidebarReadsOldAndNewTodoResults(t *testing.T) {
	m := &model{}
	m.setTodos(`{"todos":[{"content":"run the tests","status":"in_progress","activeForm":"Running the tests"}]}`)
	if len(m.todos) != 1 || m.todos[0].Content != "run the tests" || m.todos[0].Status != "in_progress" {
		t.Fatalf("TodoWrite result: %+v", m.todos)
	}
	m.setTodos(`{"todos":[{"id":"1","content":"old item","status":"cancelled"}],"summary":{"total":1}}`)
	if len(m.todos) != 1 || m.todos[0].Content != "old item" || m.todos[0].Status != "cancelled" {
		t.Fatalf("old todo result: %+v", m.todos)
	}
}

// An expanded row shows a text tool's result with real line breaks, whether
// it was stored as text or, before 2026-11-22, as a JSON object.
func TestExpandedRowsShowTextAndTheObjectsBeforeIt(t *testing.T) {
	for _, c := range []struct{ name, result, shown string }{
		{"Read", "     1\t# Log\n     2\t- a", "     1\t# Log\n     2\t- a"},
		{"Read", `{"content":"     1\t# Log\n     2\t- a","total_lines":2,"truncated":false}`, "     1\t# Log\n     2\t- a"},
		{"read_file", `{"content":"1|# Log\n2|- a"}`, "1|# Log\n2|- a"},
		{"Bash", "FAIL\n[exit code 1]", "FAIL\n[exit code 1]"},
		{"Bash", `{"output":"FAIL","exit_code":1}`, "FAIL\n[exit code 1]"},
		{"terminal", `{"output":"ok","exit_code":0}`, "ok"},
		{"BashOutput", `{"bash_id":"bash_ab","status":"running","output":"one\ntwo"}`, "one\ntwo"},
		{"Edit", `{"success":true,"diff":"--- a/a.go\n+++ b/a.go","resolved_path":"/x/a.go"}`, "--- a/a.go\n+++ b/a.go"},
		{"Glob", `{"files":["/x/a.go","/x/b.go"],"total_count":2,"truncated":false}`, "/x/a.go\n/x/b.go"},
		{"Grep", `{"counts":[{"path":"/x/a.go","count":3}],"total_matches":3,"files":1,"truncated":false}`, "/x/a.go:3"},
		{"Grep", `{"content":"a.go:1:x","matches":1,"truncated":false}`, "a.go:1:x"},
		{"Bash", `{"a": 1}`, `{"a": 1}`},
		{"Read", `{"error":"No such file: a.go","similar_files":["b.go"]}`, `{"error":"No such file: a.go","similar_files":["b.go"]}`},
		{"Bash", `{"error":"BLOCKED: rm -r x","status":"blocked","exit_code":-1,"output":""}`, `{"error":"BLOCKED: rm -r x","status":"blocked","exit_code":-1,"output":""}`},
		{"TodoWrite", `{"todos":[{"content":"a"}]}`, `{"todos":[{"content":"a"}]}`},
		{"memory", `{"success":true,"content":"x"}`, `{"success":true,"content":"x"}`},
	} {
		if got := shownResult(c.name, c.result); got != c.shown {
			t.Errorf("%s %q shows %q, want %q", c.name, c.result, got, c.shown)
		}
	}
}

// The expanded row itself draws a stored object's text, one line per line.
func TestAnExpandedRowDrawsTheTextOfAnOldResult(t *testing.T) {
	b := &block{kind: bkTool, name: "Read", label: "a.md", expanded: true,
		output: `{"content":"     1\t# Log\n     2\t- a","total_lines":2,"truncated":false}`}
	var rows []string
	for _, l := range b.drawTool(80, markdownTheme(), time.Now(), 0) {
		rows = append(rows, strings.TrimRight(stripANSI(l), " "))
	}
	if got := strings.Join(rows[1:], "\n"); got != "         1    # Log\n         2    - a" {
		t.Fatalf("the expanded rows:\n%s", strings.Join(rows, "\n"))
	}
}
