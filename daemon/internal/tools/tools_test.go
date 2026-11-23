package tools_test

// Contract tests for the shell and file tools. Every test runs in temp
// directories; no test runs a command that would do harm if a guard failed.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ewtodd/son-of-anton/daemon/internal/approval"
	"github.com/ewtodd/son-of-anton/daemon/internal/paths"
	"github.com/ewtodd/son-of-anton/daemon/internal/tools"
)

var ctx = context.Background()

type fixture struct {
	env  *tools.Env
	home string
	cwd  string
	reg  *tools.Registry
}

func setup(t *testing.T, gate *approval.Gate) *fixture {
	t.Helper()
	home := t.TempDir()
	soa := filepath.Join(home, ".son-of-anton")
	cwd := filepath.Join(home, "proj")
	for _, d := range []string{soa, cwd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	st, err := tools.NewState(cwd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if gate == nil {
		gate = approval.NewGate(approval.Default, nil, nil)
	}
	return &fixture{
		env:  &tools.Env{Policy: paths.Policy{Home: home, SoaHome: soa}, Gate: gate, State: st},
		home: home, cwd: cwd,
		reg: tools.NewRegistry(tools.Builtin()...),
	}
}

// run is a tool's result as it comes back, text or JSON.
func (f *fixture) run(t *testing.T, c context.Context, name string, args any) string {
	t.Helper()
	tool, ok := f.reg.Lookup(name)
	if !ok {
		t.Fatalf("no tool %q", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tool.Run(c, f.env, raw)
	if err != nil {
		t.Fatalf("%s: infrastructure error: %v", name, err)
	}
	return out
}

// callCtx is a JSON result: a failure, or the answer of a structured tool.
func (f *fixture) callCtx(t *testing.T, c context.Context, name string, args any) map[string]any {
	t.Helper()
	out := f.run(t, c, name, args)
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("%s returned non-JSON %q: %v", name, out, err)
	}
	return m
}

func (f *fixture) call(t *testing.T, name string, args any) map[string]any {
	t.Helper()
	return f.callCtx(t, ctx, name, args)
}

// textCtx is the success of a tool that answers in text; an error result
// fails the test.
func (f *fixture) textCtx(t *testing.T, c context.Context, name string, args any) string {
	t.Helper()
	out := f.run(t, c, name, args)
	var m map[string]any
	if json.Unmarshal([]byte(out), &m) == nil && m["error"] != nil {
		t.Fatalf("%s(%v) failed: %s", name, args, out)
	}
	return out
}

func (f *fixture) text(t *testing.T, name string, args any) string {
	t.Helper()
	return f.textCtx(t, ctx, name, args)
}

// structured is a call as a script makes it: a text tool's JSON object.
func (f *fixture) structured(t *testing.T, name string, args any) map[string]any {
	t.Helper()
	f.env.Structured = true
	defer func() { f.env.Structured = false }()
	return f.call(t, name, args)
}

// body is a text result without its bracketed notes, and the notes.
func body(text string) (string, []string) {
	lines := strings.Split(text, "\n")
	var notes []string
	for len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "[") && strings.HasSuffix(lines[len(lines)-1], "]") {
		notes = append([]string{lines[len(lines)-1]}, notes...)
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n"), notes
}

func (f *fixture) write(t *testing.T, rel, content string) string {
	t.Helper()
	p := filepath.Join(f.cwd, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) int    { n, _ := m[k].(float64); return int(n) }
func isErr(m map[string]any) bool           { return str(m, "error") != "" }

// ---- schemas ----

// The tools Claude Code has a counterpart for take its names and parameter
// names (owner, 2026-11), so a model trained on those tools calls them right.
func TestBuiltinToolsAndSchemas(t *testing.T) {
	reg := tools.NewRegistry(tools.Builtin()...)
	var names []string
	params := map[string][]string{}
	for _, s := range reg.Schemas() {
		if s.Type != "function" {
			t.Errorf("%s: type %q", s.Function.Name, s.Type)
		}
		var schema map[string]any
		if err := json.Unmarshal(s.Function.Parameters, &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: parameters must be a JSON object schema: %s", s.Function.Name, s.Function.Parameters)
		}
		if s.Function.Description == "" {
			t.Errorf("%s: no description", s.Function.Name)
		}
		props, _ := schema["properties"].(map[string]any)
		for p := range props {
			params[s.Function.Name] = append(params[s.Function.Name], p)
		}
		names = append(names, s.Function.Name)
	}
	want := map[string]string{
		"Bash":            "command,description,run_in_background,timeout",
		"BashOutput":      "bash_id,filter",
		"KillShell":       "shell_id",
		"Read":            "file_path,limit,offset",
		"Write":           "content,file_path",
		"Edit":            "file_path,new_string,old_string,replace_all",
		"Glob":            "path,pattern",
		"Grep":            "-A,-B,-C,-i,-n,glob,head_limit,multiline,output_mode,path,pattern,type",
		"TodoWrite":       "todos",
		"AskUserQuestion": "questions",
		"WebSearch":       "allowed_domains,blocked_domains,query",
		"WebFetch":        "prompt,url",
	}
	for name, ps := range want {
		if got := strings.Join(sorted(params[name]), ","); got != ps {
			t.Errorf("%s parameters = %q, want %q", name, got, ps)
		}
	}
	last := -1
	for _, want := range []string{"Bash", "BashOutput", "KillShell", "Read", "Write", "Edit", "Glob", "Grep", "TodoWrite", "AskUserQuestion"} {
		i := strings.Index(","+strings.Join(names, ",")+",", ","+want+",")
		if i <= last {
			t.Fatalf("builtin tools = %v; missing or out of order: %s", names, want)
		}
		last = i
	}
	for _, old := range []string{"terminal", "process", "read_file", "write_file", "patch", "search_files", "todo", "clarify", "web_search", "web_extract"} {
		if _, ok := reg.Lookup(old); ok {
			t.Errorf("the old name %s is still registered", old)
		}
	}
	for _, n := range names {
		if tool, ok := reg.Lookup(n); !ok || tool.Schema().Function.Name != n {
			t.Errorf("Lookup(%q) failed", n)
		}
	}
	a, _ := json.Marshal(reg.Schemas())
	b, _ := json.Marshal(tools.NewRegistry(tools.Builtin()...).Schemas())
	if string(a) != string(b) {
		t.Fatal("schemas must serialize to the same bytes every time")
	}
}

// A model that calls a tool by its old name (a resumed session's history
// shows it those) is told the new name and its parameters, but only when the
// session has the tool that replaced it.
func TestOldToolNamesPointAtTheirReplacements(t *testing.T) {
	all := func(string) bool { return true }
	for old, want := range map[string]string{
		"read_file":    "read_file is now Read (file_path, offset, limit)",
		"write_file":   "write_file is now Write (file_path, content)",
		"patch":        "patch is now Edit (file_path, old_string, new_string, replace_all)",
		"search_files": "Glob (pattern, path)",
		"terminal":     "terminal is now Bash (command, timeout in milliseconds",
		"process":      "BashOutput (bash_id, filter)",
		"todo":         "todo is now TodoWrite",
		"clarify":      "clarify is now AskUserQuestion",
		"web_search":   "web_search is now WebSearch",
		"web_extract":  "web_extract is now WebFetch (url, prompt)",
		"task":         "task is now Task (description, prompt, subagent_type, model)",
	} {
		if got := tools.RenamedTool(old, all); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want it to say %q", old, got, want)
		}
	}
	onlyRead := func(n string) bool { return n == "Read" }
	if got := tools.RenamedTool("terminal", onlyRead); got != "" {
		t.Errorf("a session without Bash is pointed at it: %q", got)
	}
	if got := tools.RenamedTool("delegate_task", all); got != "" {
		t.Errorf("a name that never was a builtin tool: %q", got)
	}
}

// ---- Read ----

func catN(n int, line string) string { return fmt.Sprintf("%6d\t%s", n, line) }

func TestReadShowsLinesTheWayCatNNumbersThem(t *testing.T) {
	f := setup(t, nil)
	f.write(t, "a.txt", "alpha\nbeta\ngamma\n")
	if got := f.text(t, "Read", map[string]any{"file_path": "a.txt"}); got != "     1\talpha\n     2\tbeta\n     3\tgamma" {
		t.Fatalf("read = %q", got)
	}
	if r := f.call(t, "Read", map[string]any{"path": "a.txt"}); !strings.Contains(str(r, "error"), "file_path, not path") {
		t.Fatalf("the old parameter name must be pointed at file_path: %v", r)
	}
}

// A script indexes Read's object, as before the text results.
func TestAScriptStillGetsReadsObject(t *testing.T) {
	f := setup(t, nil)
	f.write(t, "a.txt", "l1\nl2\nl3\n")
	r := f.structured(t, "Read", map[string]any{"file_path": "a.txt", "limit": 2})
	if str(r, "content") != catN(1, "l1")+"\n"+catN(2, "l2") || num(r, "total_lines") != 3 || r["truncated"] != true || num(r, "next_offset") != 3 {
		t.Fatalf("a script's read = %v", r)
	}
	if got := f.text(t, "Read", map[string]any{"file_path": "a.txt", "limit": 2}); strings.HasPrefix(got, "{") {
		t.Fatalf("Structured leaked into the next call: %q", got)
	}
}

func TestReadOffsetLimitAndContinuation(t *testing.T) {
	f := setup(t, nil)
	f.write(t, "a.txt", "l1\nl2\nl3\nl4\nl5\n")
	if got := f.text(t, "Read", map[string]any{"file_path": "a.txt", "offset": 2, "limit": 2}); got != catN(2, "l2")+"\n"+catN(3, "l3")+"\n[lines 2-3 of 5; continue with offset=4]" {
		t.Fatalf("read = %q", got)
	}
	if got := f.text(t, "Read", map[string]any{"file_path": "a.txt", "offset": 4}); got != catN(4, "l4")+"\n"+catN(5, "l5") {
		t.Fatalf("read to the end = %q", got)
	}
	if got := f.text(t, "Read", map[string]any{"file_path": "a.txt", "offset": 9}); got != "[offset 9 is past the end: the file has 5 lines]" {
		t.Fatalf("an offset past the end = %q", got)
	}
}

func TestReadDefaultLimitIs2000(t *testing.T) {
	f := setup(t, nil)
	var b strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&b, "%d\n", i)
	}
	f.write(t, "big.txt", b.String())
	content, notes := body(f.text(t, "Read", map[string]any{"file_path": "big.txt"}))
	lines := strings.Split(content, "\n")
	if len(lines) != 2000 || lines[1999] != catN(2000, "2000") || strings.Join(notes, "|") != "[lines 1-2000 of 2500; continue with offset=2001]" {
		t.Fatalf("got %d lines, the last %q, notes %q", len(lines), lines[len(lines)-1], notes)
	}
	content, notes = body(f.text(t, "Read", map[string]any{"file_path": "big.txt", "limit": 2500}))
	if len(strings.Split(content, "\n")) != 2500 || len(notes) != 0 {
		t.Fatalf("a limit over 2000 is honoured: notes %q", notes)
	}
}

func TestReadCutsLongLinesAndHonorsTheCharacterBudget(t *testing.T) {
	f := setup(t, nil)
	f.write(t, "long.txt", strings.Repeat("x", 5000)+"\nshort\n"+strings.Repeat("z", 2001)+"\n")
	content, notes := body(f.text(t, "Read", map[string]any{"file_path": "long.txt"}))
	first := strings.SplitN(content, "\n", 2)[0]
	if !strings.HasSuffix(first, "... [truncated]") || len(first) > 2100 {
		t.Fatalf("long line came back as %d chars: %q...", len(first), first[:40])
	}
	if strings.Join(notes, "|") != "[lines 1 and 3 cut at 2000 characters]" {
		t.Fatalf("the cut lines are not named: %q", notes)
	}

	var b strings.Builder
	for i := 0; i < 80; i++ {
		b.WriteString(strings.Repeat("y", 1900) + "\n")
	}
	f.write(t, "wide.txt", b.String())
	content, notes = body(f.text(t, "Read", map[string]any{"file_path": "wide.txt"}))
	last := len(strings.Split(content, "\n"))
	if len(content) > 100_000 || last < 2 || last >= 80 ||
		strings.Join(notes, "|") != fmt.Sprintf("[lines 1-%d of 80; continue with offset=%d]", last, last+1) {
		t.Fatalf("budget: %d chars in %d lines, notes %q", len(content), last, notes)
	}
	if !strings.HasPrefix(content[strings.LastIndex(content, "\n")+1:], catN(last, "")) {
		t.Fatal("a budget cut must stop at a whole line")
	}
	f.write(t, "many.txt", strings.Repeat(strings.Repeat("w", 2001)+"\n", 7))
	if _, notes := body(f.text(t, "Read", map[string]any{"file_path": "many.txt"})); strings.Join(notes, "|") != "[lines 1, 2, 3, 4, 5 and 2 more cut at 2000 characters]" {
		t.Fatalf("many cut lines: %q", notes)
	}
}

func TestReadRefusals(t *testing.T) {
	f := setup(t, nil)
	f.write(t, "bin.dat", "abc\x00def")
	if r := f.call(t, "Read", map[string]any{"file_path": "bin.dat"}); !strings.Contains(strings.ToLower(str(r, "error")), "binary") {
		t.Errorf("binary file: %v", r)
	}
	if err := os.MkdirAll(filepath.Join(f.cwd, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, "Read", map[string]any{"file_path": "dir"}); !isErr(r) {
		t.Errorf("directory: %v", r)
	}
	f.write(t, "notes.txt", "x\n")
	r := f.call(t, "Read", map[string]any{"file_path": "note.txt"})
	similar, _ := json.Marshal(r["similar_files"])
	if !isErr(r) || !strings.Contains(string(similar), "notes.txt") {
		t.Errorf("missing file with a near name: %v", r)
	}
	f.write(t, ".env", "SECRET=hunter2\n")
	r = f.call(t, "Read", map[string]any{"file_path": ".env"})
	if !isErr(r) || strings.Contains(fmt.Sprint(r), "hunter2") {
		t.Errorf(".env must be refused without leaking it: %v", r)
	}
	f.write(t, "empty.txt", "")
	if got := f.text(t, "Read", map[string]any{"file_path": "empty.txt"}); got != "[the file is empty]" {
		t.Errorf("empty file: %q", got)
	}
}

// The binary sniff reads a window of the file's start; a text file whose
// window ends inside a character is still text. On 2026-11-07 a notes file
// with an en-dash across byte 8192 read as binary.
func TestReadTextWhoseSniffWindowEndsInsideACharacter(t *testing.T) {
	f := setup(t, nil)
	// lead bytes of short lines, so Read's line cut keeps the tail.
	pad := func(lead int) string {
		return strings.Repeat(strings.Repeat("a", 99)+"\n", lead/100) + strings.Repeat("a", lead%100)
	}
	for _, lead := range []int{8189, 8190, 8191} {
		name := fmt.Sprintf("dash%d.md", lead)
		f.write(t, name, pad(lead)+"– and \U0001F431 after\nline two\n")
		got := f.text(t, "Read", map[string]any{"file_path": name})
		if !strings.Contains(got, "– and \U0001F431 after") || !strings.HasSuffix(got, "\n"+catN(lead/100+2, "line two")) {
			t.Errorf("%d bytes before the dash: %.80q", lead, got[max(0, len(got)-80):])
		}
	}
	for _, lead := range []int{8189, 8190, 8191} {
		name := fmt.Sprintf("cat%d.md", lead)
		f.write(t, name, pad(lead)+"\U0001F431\n")
		f.text(t, "Read", map[string]any{"file_path": name})
	}
	for name, tail := range map[string]string{"ff.dat": "\xff", "cont.dat": "\x80", "lead.dat": "\xc0"} {
		f.write(t, name, strings.Repeat("a", 8191)+tail+"rest\n")
		if r := f.call(t, "Read", map[string]any{"file_path": name}); !strings.Contains(strings.ToLower(str(r, "error")), "binary") {
			t.Errorf("%s: a byte that is not UTF-8 at the window's edge must still be binary: %v", name, r)
		}
	}
}

func TestReadResolvesRelativeToTheSessionAndTilde(t *testing.T) {
	f := setup(t, nil)
	if err := os.WriteFile(filepath.Join(f.home, "top.txt"), []byte("home file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := f.text(t, "Read", map[string]any{"file_path": "~/top.txt"}); got != catN(1, "home file") {
		t.Fatalf("~ path: %q", got)
	}
	f.write(t, "sub/x.txt", "in sub\n")
	f.text(t, "Bash", map[string]any{"command": "cd sub"})
	if got := f.text(t, "Read", map[string]any{"file_path": "x.txt"}); got != catN(1, "in sub") {
		t.Fatalf("a relative path must follow the session's cwd after cd: %q", got)
	}
}

// ---- Write ----

func TestWriteCreatesANewFileWithoutARead(t *testing.T) {
	f := setup(t, nil)
	got := f.text(t, "Write", map[string]any{"file_path": "a/b/c.txt", "content": "hello\n"})
	p := filepath.Join(f.cwd, "a", "b", "c.txt")
	if read(t, p) != "hello\n" || got != "Wrote 6 bytes to "+p+" (created, with its missing directories)." {
		t.Fatalf("write = %q", got)
	}
	// The session wrote it, so it knows all of it: no read is needed to
	// write it again.
	if got := f.text(t, "Write", map[string]any{"file_path": "a/b/c.txt", "content": "bye\n"}); read(t, p) != "bye\n" || got != "Wrote 4 bytes to "+p+"." {
		t.Fatalf("overwrite of its own file = %q", got)
	}
	if got := f.text(t, "Write", map[string]any{"file_path": "a/b/d.txt", "content": ""}); got != "Wrote 0 bytes to "+filepath.Join(f.cwd, "a", "b", "d.txt")+" (created)." {
		t.Fatalf("a new file in a directory that exists = %q", got)
	}
	r := f.structured(t, "Write", map[string]any{"file_path": "a/b/c.txt", "content": "again\n"})
	if num(r, "bytes_written") != 6 || r["verified"] != true || r["dirs_created"] != false || str(r, "resolved_path") != p {
		t.Fatalf("a script's write = %v", r)
	}
}

func TestWriteOverAFileNeedsAWholeReadFirst(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "s.txt", "v1\n")
	r := f.call(t, "Write", map[string]any{"file_path": "s.txt", "content": "v2\n"})
	if !strings.Contains(str(r, "error"), "has not been read") || read(t, p) != "v1\n" {
		t.Fatalf("a write over an unread file = %v; file %q", r, read(t, p))
	}
	f.text(t, "Read", map[string]any{"file_path": "s.txt"})
	if f.text(t, "Write", map[string]any{"file_path": "s.txt", "content": "v2\n"}); read(t, p) != "v2\n" {
		t.Fatalf("a write after a read left %q", read(t, p))
	}

	// A read of part of a file does not let Write replace all of it; reading
	// the rest, in any order, does.
	q := f.write(t, "long.txt", "1\n2\n3\n4\n5\n6\n")
	f.text(t, "Read", map[string]any{"file_path": "long.txt", "offset": 4})
	r = f.call(t, "Write", map[string]any{"file_path": "long.txt", "content": "new\n"})
	if !strings.Contains(str(r, "error"), "only in part (lines 4-6 of its 6 lines)") || read(t, q) != "1\n2\n3\n4\n5\n6\n" {
		t.Fatalf("a write after a partial read = %v", r)
	}
	f.text(t, "Read", map[string]any{"file_path": "long.txt", "limit": 3})
	if f.text(t, "Write", map[string]any{"file_path": "long.txt", "content": "new\n"}); read(t, q) != "new\n" {
		t.Fatalf("a write after reading every part left %q", read(t, q))
	}

	// The head of a file is not all of it either.
	h := f.write(t, "head.txt", "1\n2\n3\n4\n")
	f.text(t, "Read", map[string]any{"file_path": "head.txt", "limit": 2})
	r = f.call(t, "Write", map[string]any{"file_path": "head.txt", "content": "new\n"})
	if !strings.Contains(str(r, "error"), "only in part (lines 1-2 of its 4 lines)") || read(t, h) != "1\n2\n3\n4\n" {
		t.Fatalf("a write after reading the head = %v", r)
	}
}

func TestWriteIsRefusedWhenTheFileChangedSinceTheRead(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "s.txt", "v1\n")
	f.text(t, "Read", map[string]any{"file_path": "s.txt"})
	if err := os.WriteFile(p, []byte("changed elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := f.call(t, "Write", map[string]any{"file_path": "s.txt", "content": "v2\n"})
	if !strings.Contains(str(r, "error"), "changed on disk since") || read(t, p) != "changed elsewhere\n" {
		t.Fatalf("a write over a changed file = %v; file %q", r, read(t, p))
	}
	f.text(t, "Read", map[string]any{"file_path": "s.txt"})
	f.text(t, "Write", map[string]any{"file_path": "s.txt", "content": "v2\n"})

	// A file touched but holding the same bytes has not changed.
	if err := os.WriteFile(p, []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(p, later, later)
	f.text(t, "Write", map[string]any{"file_path": "s.txt", "content": "v3\n"})

	// A change of the same size, with the time set back, is still a change.
	fi, _ := os.Stat(p)
	if err := os.WriteFile(p, []byte("v9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
	if r := f.call(t, "Write", map[string]any{"file_path": "s.txt", "content": "v4\n"}); !strings.Contains(str(r, "error"), "changed on disk since") {
		t.Fatalf("a same-size change = %v", r)
	}
}

func TestWriteKeepsAnExistingMode(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "run.sh", "#!/bin/sh\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	f.text(t, "Read", map[string]any{"file_path": "run.sh"})
	f.text(t, "Write", map[string]any{"file_path": "run.sh", "content": "#!/bin/sh\necho hi\n"})
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want 0755 kept", fi.Mode().Perm())
	}
}

func TestWriteRefusesDeniedPaths(t *testing.T) {
	f := setup(t, approval.NewGate(approval.Yolo, nil, nil))
	target := filepath.Join(f.home, ".ssh", "config")
	r := f.call(t, "Write", map[string]any{"file_path": target, "content": "Host x\n"})
	if !isErr(r) {
		t.Fatalf("write to ~/.ssh/config even in yolo: %v", r)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("a denied write must not create the file")
	}
}

func TestWriteProtectedFilesNeedApproval(t *testing.T) {
	f := setup(t, approval.NewGate(approval.Yolo, nil, nil))
	if r := f.call(t, "Write", map[string]any{"file_path": "AGENTS.md", "content": "x"}); !isErr(r) {
		t.Fatalf("AGENTS.md with nobody to ask: %v", r)
	}
	if _, err := os.Stat(filepath.Join(f.cwd, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("a refused protected write must not create the file")
	}
	asked := 0
	f.env.Gate = approval.NewGate(approval.Yolo, func(context.Context, approval.Request) (approval.Choice, error) {
		asked++
		return approval.Once, nil
	}, nil)
	if f.text(t, "Write", map[string]any{"file_path": "AGENTS.md", "content": "rules\n"}); asked != 1 {
		t.Fatalf("approved protected write asked %d times", asked)
	}
	// An unread file is refused before anyone is asked to approve the write.
	f.write(t, "CLAUDE.md", "old\n")
	if r := f.call(t, "Write", map[string]any{"file_path": "CLAUDE.md", "content": "new\n"}); !isErr(r) || asked != 1 {
		t.Fatalf("an unread protected file: %v (asked %d)", r, asked)
	}
}

// On 2026-11-10 and 11 a chat model wrote the read tool's display of a notes
// file back as the file, and the file took a layer of line numbers each time.
// Read's display is cat -n's now; the "N|" one it had before is still caught,
// since a resumed session's history shows it, and so is the JSON result Read
// answered with until 2026-11-22.
func TestWriteRefusesReadsOutputPastedBack(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "notes.md", "# Notes\n\n- a\n")
	shown := f.text(t, "Read", map[string]any{"file_path": "notes.md"})
	result, _ := json.Marshal(f.structured(t, "Read", map[string]any{"file_path": "notes.md"}))
	cut := f.text(t, "Read", map[string]any{"file_path": "notes.md", "limit": 2})
	old, _ := json.Marshal(map[string]any{"content": "1|# Notes\n2|\n3|- a", "total_lines": 3})
	for name, content := range map[string]string{
		"Read's text":                   shown + "\n",
		"Read's text with its note":     cut,
		"Read's old JSON result":        string(result),
		"a stretch from an offset":      catN(7, "x") + "\n" + catN(8, "y") + "\n" + catN(9, "z"),
		"numbers stacked by repeats":    catN(1, catN(1, "# Notes")) + "\n" + catN(2, catN(2, "")),
		"a number wider than six":       catN(1234567, "a") + "\n" + catN(1234568, "b"),
		"the old display":               "1|# Notes\n2|\n3|- a\n",
		"the old whole result":          string(old),
		"old numbers stacked by repeat": "1|1|# Notes\n2|2|\n3|3|- a",
	} {
		if r := f.call(t, "Write", map[string]any{"file_path": "notes.md", "content": content}); !strings.Contains(str(r, "error"), "Read's display of a file") {
			t.Errorf("%s: write = %v", name, r)
		}
	}
	if read(t, p) != "# Notes\n\n- a\n" {
		t.Fatalf("the file changed: %q", read(t, p))
	}
	for i, content := range []string{
		"| a | b |\n|---|---|\n| 1 | 2 |\n", "1|only one line\n", "1|a\n3|b\n", "01|a\n02|b\n", "0|a\n1|b\n",
		"+1|a\n+2|b\n", `{"content": "1|a"}`,
		"1\talpha\n2\tbeta\n", "id\tname\n1\ta\n2\tb\n", catN(1, "only one line") + "\n", "  1\ta\n  2\tb\n", catN(1, "a") + "\n" + catN(3, "b"),
		catN(1, "a") + "\n[a bracketed line]\n",
	} {
		f.text(t, "Write", map[string]any{"file_path": fmt.Sprintf("ok%d.txt", i), "content": content})
	}
}

// From 2026-11-12 the chat model, shown Read's JSON result with its lines
// escaped into one, wrote that view back: notes files flattened to one line
// of \n and \t escapes, with the numbers and the {"content": ...} wrapper in
// them. Written with the backslashes as plain characters, as a raw argument
// string carries them.
func TestWriteRefusesTextWhoseLineBreaksAreEscapes(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "log.md", "# Log\n- a\n")
	f.text(t, "Read", map[string]any{"file_path": "log.md"})
	display := `     1\t# Log\n     2\t- a`
	for name, content := range map[string]string{
		"the numbered lines, escaped":        display,
		"with a trailing escape":             display + `\n`,
		"inside the result's opening":        `{"content":"` + display,
		"the whole old result, cut short":    `{"content": "` + display + `", "total_lines": 2, "file_size": 10, "trunc`,
		"with a backslash of the file's own": `     1\t# C:\\notes\n     2\t- a`,
	} {
		r := f.call(t, "Write", map[string]any{"file_path": "log.md", "content": content})
		if e := str(r, "error"); !strings.Contains(e, "Read's display of a file flattened to one line") || !strings.Contains(e, "real line breaks") {
			t.Errorf("%s: write = %v", name, r)
		}
	}
	for name, content := range map[string]string{
		"a note written as one line": `# Log\n\n- a\n- b\n`,
		"a markdown table":           `| day | done |\n|---|---|\n| 2026-11-22 (Sun) | the list |`,
		"two escapes":                `first\nsecond\nthird`,
	} {
		if r := f.call(t, "Write", map[string]any{"file_path": "log.md", "content": content}); str(r, "error") !=
			`Nothing was written: the text has \n escapes where line breaks belong; write real line breaks.` {
			t.Errorf("%s: write = %v", name, r)
		}
	}
	if read(t, p) != "# Log\n- a\n" {
		t.Fatalf("the file changed: %q", read(t, p))
	}
	for i, content := range []string{
		`fmt.Println("one line\n")`,                      // a single escape
		"printf 'a\\nb\\nc\\n'\necho done\n",             // escapes beside real line breaks
		`{"text": "no escapes at all"}`,                  // none
		"     1\\tlooks numbered\n     2\\tbut is not\n", // real line breaks
	} {
		f.text(t, "Write", map[string]any{"file_path": fmt.Sprintf("ok%d.txt", i), "content": content})
		if got := read(t, filepath.Join(f.cwd, fmt.Sprintf("ok%d.txt", i))); got != content {
			t.Errorf("%q was written as %q", content, got)
		}
	}
}

// On 2026-11-12 the same model put its whole call, path and all, inside content.
func TestWriteSaysWhenTheArgumentsAreInsideContent(t *testing.T) {
	f := setup(t, nil)
	for _, key := range []string{"file_path", "path"} {
		nested, _ := json.Marshal(map[string]any{"content": "hello", key: "x.txt"})
		if r := f.call(t, "Write", map[string]any{"content": string(nested)}); !strings.Contains(str(r, "error"), "pass file_path and content as Write's own arguments") {
			t.Fatalf("%s inside content: write = %v", key, r)
		}
	}
	if r := f.call(t, "Write", map[string]any{"content": "hello"}); str(r, "error") != "file_path is required" {
		t.Fatalf("a plain missing file_path = %v", r)
	}
	if r := f.call(t, "Write", map[string]any{"path": "x.txt", "content": "hello"}); !strings.Contains(str(r, "error"), "file_path, not path") {
		t.Fatalf("the old parameter name = %v", r)
	}
}

func TestWriteRequiresContent(t *testing.T) {
	f := setup(t, nil)
	if r := f.call(t, "Write", map[string]any{"file_path": "x.txt"}); !isErr(r) {
		t.Fatalf("missing content: %v", r)
	}
}

// ---- Edit ----

// readThen reads rel in the session, as Edit and Write need.
func (f *fixture) readThen(t *testing.T, rel string) {
	t.Helper()
	f.text(t, "Read", map[string]any{"file_path": rel})
}

// edited is an Edit's success: the file it names, then the diff.
func (f *fixture) edited(t *testing.T, args map[string]any) (head, diff string) {
	t.Helper()
	head, diff, _ = strings.Cut(f.text(t, "Edit", args), "\n")
	return head, diff
}

func TestEditReplacesAUniqueMatchAndReturnsADiff(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "m.go", "package m\n\nconst A = 1\n")
	f.readThen(t, "m.go")
	head, d := f.edited(t, map[string]any{"file_path": "m.go", "old_string": "const A = 1", "new_string": "const A = 2"})
	if head != "Edited "+p || read(t, p) != "package m\n\nconst A = 2\n" {
		t.Fatalf("edit = %q; file %q", head, read(t, p))
	}
	if !strings.HasPrefix(d, "--- a/m.go\n+++ b/m.go\n@@ ") || !strings.Contains(d, "\n-const A = 1\n+const A = 2\n") {
		t.Fatalf("diff = %q", d)
	}
	// Its own edit leaves the session knowing the file: a second needs no read.
	f.edited(t, map[string]any{"file_path": "m.go", "old_string": "const A = 2", "new_string": "const A = 3"})
	r := f.structured(t, "Edit", map[string]any{"file_path": "m.go", "old_string": "const A = 3", "new_string": "const A = 4"})
	if r["success"] != true || !strings.Contains(str(r, "diff"), "+const A = 4") || str(r, "resolved_path") != p {
		t.Fatalf("a script's edit = %v", r)
	}
}

func TestEditNeedsAReadAndAnUnchangedFile(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "m.txt", "one\ntwo\nthree\n")
	r := f.call(t, "Edit", map[string]any{"file_path": "m.txt", "old_string": "two", "new_string": "2"})
	if !strings.Contains(str(r, "error"), "has not been read") || read(t, p) != "one\ntwo\nthree\n" {
		t.Fatalf("an edit of an unread file = %v", r)
	}
	// Part of the file is enough for Edit.
	f.text(t, "Read", map[string]any{"file_path": "m.txt", "offset": 2, "limit": 1})
	f.edited(t, map[string]any{"file_path": "m.txt", "old_string": "two", "new_string": "2"})
	if err := os.WriteFile(p, []byte("one\n2\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = f.call(t, "Edit", map[string]any{"file_path": "m.txt", "old_string": "one", "new_string": "1"})
	if !strings.Contains(str(r, "error"), "changed on disk since") || read(t, p) != "one\n2\nthree\nfour\n" {
		t.Fatalf("an edit of a file changed since the read = %v", r)
	}
}

func TestEditRefusesAMatchThatCutsAWord(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "g.txt", "- The Ritual (2017, David Bruckner) — **watched twice, \"solid\"**\n- Gerald's Game (2017, Mike Flanagan)\n- Perfect Blue (1997, Satoshi Kon)\n")
	f.readThen(t, "g.txt")
	// The regression from the movie log: this old_string only matches inside
	// "Gerald's Game"; the edit must be refused, not mangle the file.
	r := f.call(t, "Edit", map[string]any{"file_path": "g.txt", "old_string": "rald's Game (2017, Mike Flanagan)", "new_string": "Gerald's Game (2017, Mike Flanagan)"})
	if !strings.Contains(str(r, "error"), "only inside a larger word") || read(t, p) != "- The Ritual (2017, David Bruckner) — **watched twice, \"solid\"**\n- Gerald's Game (2017, Mike Flanagan)\n- Perfect Blue (1997, Satoshi Kon)\n" {
		t.Fatalf("a partial-word edit = %v; file %q", r, read(t, p))
	}
	// The whole entry on its boundary still edits.
	if f.edited(t, map[string]any{"file_path": "g.txt", "old_string": "- Gerald's Game (2017, Mike Flanagan)", "new_string": "- Gerald's Game (2017, Mike Flanagan) — watched twice"}); !strings.Contains(read(t, p), "— watched twice") {
		t.Fatalf("the whole entry edit left %q", read(t, p))
	}
	// A match that starts with a line break or punctuation cuts no word,
	// whatever ends the line before it.
	q := f.write(t, "h.md", "- one\n---\n- two(2017)\n")
	f.readThen(t, "h.md")
	if f.edited(t, map[string]any{"file_path": "h.md", "old_string": "\n---\n", "new_string": "\n\n---\n\n"}); read(t, q) != "- one\n\n---\n\n- two(2017)\n" {
		t.Fatalf("a separator after a word left %q", read(t, q))
	}
	if f.edited(t, map[string]any{"file_path": "h.md", "old_string": "(2017)", "new_string": "(2018)"}); read(t, q) != "- one\n\n---\n\n- two(2018)\n" {
		t.Fatalf("a bracketed year against a word left %q", read(t, q))
	}
	if f.edited(t, map[string]any{"file_path": "h.md", "old_string": "two(", "new_string": "three("}); read(t, q) != "- one\n\n---\n\n- three(2018)\n" {
		t.Fatalf("a match ending in punctuation before a word left %q", read(t, q))
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "h.md", "old_string": "thre", "new_string": "four"}); !strings.Contains(str(r, "error"), "only inside a larger word") {
		t.Fatalf("a match that ends inside a word = %v", r)
	}
}

func TestEditRefusesAmbiguityUnlessReplaceAll(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "d.txt", "x = 1\ny = 2\nx = 1\n")
	f.readThen(t, "d.txt")
	r := f.call(t, "Edit", map[string]any{"file_path": "d.txt", "old_string": "x = 1", "new_string": "x = 9"})
	if !isErr(r) || !strings.Contains(str(r, "error"), "2") || read(t, p) != "x = 1\ny = 2\nx = 1\n" {
		t.Fatalf("ambiguous edit = %v", r)
	}
	if f.edited(t, map[string]any{"file_path": "d.txt", "old_string": "x = 1", "new_string": "x = 9", "replace_all": true}); read(t, p) != "x = 9\ny = 2\nx = 9\n" {
		t.Fatalf("replace_all left %q", read(t, p))
	}
}

func TestEditToleratesWhitespaceAndReindents(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "f.go", "func f() int {\n\treturn 1\n}\n")
	f.readThen(t, "f.go")
	if f.edited(t, map[string]any{"file_path": "f.go", "old_string": "    return 1", "new_string": "    return 2"}); read(t, p) != "func f() int {\n\treturn 2\n}\n" {
		t.Fatalf("indentation-flexible edit left %q", read(t, p))
	}
	q := f.write(t, "g.py", "call(a, b)\n")
	f.readThen(t, "g.py")
	if f.edited(t, map[string]any{"file_path": "g.py", "old_string": "call(a,   b)", "new_string": "call(a, c)"}); read(t, q) != "call(a, c)\n" {
		t.Fatalf("whitespace-normalized edit left %q", read(t, q))
	}
}

func TestEditEdgeCases(t *testing.T) {
	f := setup(t, nil)
	p := f.write(t, "e.txt", "hello world\n")
	f.readThen(t, "e.txt")
	if r := f.call(t, "Edit", map[string]any{"file_path": "e.txt", "old_string": "absent text", "new_string": "x"}); !isErr(r) {
		t.Errorf("no match: %v", r)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "e.txt", "old_string": "", "new_string": "x"}); !strings.Contains(str(r, "error"), "already has content") {
		t.Errorf("empty old_string on a file with content: %v", r)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "e.txt", "old_string": "hello", "new_string": "hello"}); !isErr(r) {
		t.Errorf("identical strings: %v", r)
	}
	f.edited(t, map[string]any{"file_path": "e.txt", "old_string": "hello world", "new_string": "goodbye world"})
	if got := f.text(t, "Edit", map[string]any{"file_path": "e.txt", "old_string": "hello world", "new_string": "goodbye world"}); got != "No change: "+p+" already holds new_string, so this edit was made before." || read(t, p) != "goodbye world\n" {
		t.Errorf("an already-applied edit = %q", got)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": filepath.Join(f.home, ".ssh", "known_hosts"), "old_string": "a", "new_string": "b"}); !isErr(r) {
		t.Errorf("edit of a denied path: %v", r)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "absent.txt", "old_string": "a", "new_string": "b"}); !strings.Contains(str(r, "error"), "No such file") {
		t.Errorf("edit of a missing file: %v", r)
	}
}

func TestEditWithAnEmptyOldStringCreatesAFile(t *testing.T) {
	f := setup(t, nil)
	n := filepath.Join(f.cwd, "new", "n.txt")
	head, d := f.edited(t, map[string]any{"file_path": "new/n.txt", "old_string": "", "new_string": "first\n"})
	if head != "Created "+n || read(t, n) != "first\n" || !strings.Contains(d, "+first") {
		t.Fatalf("create = %q, %q", head, d)
	}
	q := f.write(t, "blank.txt", "")
	f.readThen(t, "blank.txt")
	if head, _ := f.edited(t, map[string]any{"file_path": "blank.txt", "old_string": "", "new_string": "filled\n"}); head != "Edited "+q || read(t, q) != "filled\n" {
		t.Fatalf("filling an empty file = %q", head)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "new/m.md", "old_string": "", "new_string": `# Log\n\n- a\n`}); !strings.Contains(str(r, "error"), "write real line breaks") {
		t.Fatalf("a new file of escapes = %v", r)
	}
}

// The chat model's edits, made from Read's escaped view (2026-11-12 to 22):
// a new table row that began with \n, and a separator sought as \n---\n.
// The backslashes are plain characters, as a raw argument string carries
// them.
func TestEditSaysWhenLineBreaksAreEscapes(t *testing.T) {
	f := setup(t, nil)
	table := "# Done\n\n| day | done |\n|---|---|\n| 2026-11-21 (Sat) | the list |\n"
	p := f.write(t, "done.md", table)
	f.readThen(t, "done.md")
	r := f.call(t, "Edit", map[string]any{"file_path": "done.md", "old_string": "| 2026-11-21 (Sat) | the list |",
		"new_string": `| 2026-11-21 (Sat) | the list |\n| 2026-11-22 (Sun) | the notes |`})
	if str(r, "error") != `Nothing was changed: new_string has \n escapes where line breaks belong, and done.md has none; write real line breaks.` {
		t.Fatalf("a row added after an escape = %v", r)
	}
	r = f.call(t, "Edit", map[string]any{"file_path": "done.md", "old_string": "|---|---|", "new_string": `|---|---|\n| 2026-11-22 (Sun) | the notes |`})
	if !strings.Contains(str(r, "error"), "new_string has \\n escapes") || read(t, p) != table {
		t.Fatalf("the production shape = %v; file %q", r, read(t, p))
	}
	// Real line breaks go in.
	f.edited(t, map[string]any{"file_path": "done.md", "old_string": "| 2026-11-21 (Sat) | the list |",
		"new_string": "| 2026-11-21 (Sat) | the list |\n| 2026-11-22 (Sun) | the notes |"})

	log := f.write(t, "log.md", "- one\n---\n- two\n")
	f.readThen(t, "log.md")
	r = f.call(t, "Edit", map[string]any{"file_path": "log.md", "old_string": `\n---\n`, "new_string": `\n\n---\n\n`})
	if e := str(r, "error"); !strings.HasPrefix(e, "old_string does not occur in log.md, but it would with its \\n and \\t escapes as the line breaks") ||
		!strings.Contains(e, "write real line breaks") || read(t, log) != "- one\n---\n- two\n" {
		t.Fatalf("an escaped separator = %v", r)
	}
	r = f.call(t, "Edit", map[string]any{"file_path": "log.md", "old_string": `- one\n---`, "new_string": "- one\n- more\n---"})
	if !strings.Contains(str(r, "error"), "but it would with its") {
		t.Fatalf("an escaped old_string beside a real new_string = %v", r)
	}
	tsv := f.write(t, "t.tsv", "a\tb\n")
	f.readThen(t, "t.tsv")
	if r := f.call(t, "Edit", map[string]any{"file_path": "t.tsv", "old_string": `a\tb`, "new_string": "a\tc"}); !strings.Contains(str(r, "error"), "but it would with its") || read(t, tsv) != "a\tb\n" {
		t.Fatalf("an escaped tab = %v", r)
	}
	if r := f.call(t, "Edit", map[string]any{"file_path": "log.md", "old_string": `\nnothing\n`, "new_string": "x"}); strings.Contains(str(r, "error"), "but it would") {
		t.Fatalf("escapes that would not match either = %v", r)
	}

	// Source that holds \n escapes keeps them, in the file and in an edit.
	src := f.write(t, "m.go", "package m\n\nvar s = \"a\\nb\"\n")
	f.readThen(t, "m.go")
	if f.edited(t, map[string]any{"file_path": "m.go", "old_string": `"a\nb"`, "new_string": `"a\nb\nc"`}); read(t, src) != "package m\n\nvar s = \"a\\nb\\nc\"\n" {
		t.Fatalf("an escape in source = %q", read(t, src))
	}
	// A file with no escape yet takes its first only beside a real line
	// break: on one line it is the shape of the failure.
	plain := f.write(t, "p.go", "package p\n\nvar s = \"\"\n")
	f.readThen(t, "p.go")
	if r := f.call(t, "Edit", map[string]any{"file_path": "p.go", "old_string": `var s = ""`, "new_string": `var s = "x\n"`}); !strings.Contains(str(r, "error"), "new_string has \\n escapes") {
		t.Fatalf("a first escape on one line = %v", r)
	}
	if f.edited(t, map[string]any{"file_path": "p.go", "old_string": `var s = ""`, "new_string": "var s = \"a\\n\"\nvar t = 1"}); read(t, plain) != "package p\n\nvar s = \"a\\n\"\nvar t = 1\n" {
		t.Fatalf("an escape beside real line breaks = %q", read(t, plain))
	}
	if f.edited(t, map[string]any{"file_path": "p.go", "old_string": "var t = 1", "new_string": `var t = "x\n"`}); !strings.Contains(read(t, plain), `var t = "x\n"`) {
		t.Fatalf("a file that holds an escape takes another: %q", read(t, plain))
	}
}

// ---- Glob and Grep ----

func searchFixture(t *testing.T) *fixture {
	f := setup(t, nil)
	f.write(t, "a.go", "package a\nfunc Hello() {}\n")
	f.write(t, "b.txt", "hello world\n")
	f.write(t, "c.go", "package c\n")
	f.write(t, "many.txt", "hit 1\nmiss\nhit 2\nhit 3\nhit 4\nhit 5\n")
	f.write(t, "sub/deep/d.go", "package d\n// Hello again\n")
	f.write(t, "sub/e.ts", "let hello = 1\n")
	// Distinct times, oldest first in this order, so newest-first is testable.
	for i, rel := range []string{"many.txt", "b.txt", "c.go", "sub/e.ts", "sub/deep/d.go", "a.go"} {
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		if err := os.Chtimes(filepath.Join(f.cwd, rel), at, at); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// listed is a path list's base names, comma-joined, with its notes; a
// "nothing matched" answer is no names.
func listed(t *testing.T, text string) (string, []string) {
	t.Helper()
	if text == "No files match." || text == "No matches." {
		return "", nil
	}
	list, notes := body(text)
	var out []string
	for _, p := range strings.Split(list, "\n") {
		if !filepath.IsAbs(p) {
			t.Fatalf("not a path: %q in %q", p, text)
		}
		out = append(out, filepath.Base(p))
	}
	return strings.Join(out, ","), notes
}

func TestGlobMatchesPathsNewestFirst(t *testing.T) {
	f := searchFixture(t)
	for pattern, want := range map[string]string{
		"*.go":        "a.go,d.go,c.go", // no slash: any depth, newest first
		"**/*.go":     "a.go,d.go,c.go",
		"sub/**/*.go": "d.go",
		"sub/*.ts":    "e.ts",
		"/*.go":       "a.go,c.go", // a leading slash anchors at the root
		"*.{ts,txt}":  "e.ts,b.txt,many.txt",
		"sub/**":      "d.go,e.ts",
	} {
		if got, notes := listed(t, f.text(t, "Glob", map[string]any{"pattern": pattern})); got != want || notes != nil {
			t.Errorf("Glob %q = %q %q, want %q", pattern, got, notes, want)
		}
	}
	if got := f.text(t, "Glob", map[string]any{"pattern": "nothing-here.sh"}); got != "No files match." {
		t.Errorf("no match = %q", got)
	}
	if got, _ := listed(t, f.text(t, "Glob", map[string]any{"pattern": "*.go", "path": "sub"})); got != "d.go" {
		t.Errorf("Glob in path: %q", got)
	}
	abs := filepath.Join(f.cwd, "sub") + "/**/*.go"
	if got, _ := listed(t, f.text(t, "Glob", map[string]any{"pattern": abs})); got != "d.go" {
		t.Errorf("an absolute pattern: %q", got)
	}
	if got, _ := listed(t, f.text(t, "Glob", map[string]any{"pattern": "*.txt", "path": "b.txt"})); got != "b.txt" {
		t.Errorf("a path naming a matching file: %q", got)
	}
	if got := f.text(t, "Glob", map[string]any{"pattern": "*.go", "path": "b.txt"}); got != "No files match." {
		t.Errorf("a path naming a file the pattern misses: %q", got)
	}
	if r := f.call(t, "Glob", map[string]any{"pattern": "x", "path": "no/such/dir"}); !isErr(r) || !strings.Contains(str(r, "error"), "no/such/dir") {
		t.Errorf("missing path: %v", r)
	}
	if r := f.structured(t, "Glob", map[string]any{"pattern": "*.go"}); num(r, "total_count") != 3 || r["truncated"] != false {
		t.Errorf("a script's glob = %v", r)
	}
}

func TestGlobSaysWhenItCutsTheList(t *testing.T) {
	f := setup(t, nil)
	for i := range 103 {
		f.write(t, fmt.Sprintf("f%03d.txt", i), "x\n")
	}
	got, notes := listed(t, f.text(t, "Glob", map[string]any{"pattern": "*.txt"}))
	if strings.Count(got, ",") != 99 || strings.Join(notes, "|") != "[100 of 103 files; narrow the pattern or the path for the rest]" {
		t.Fatalf("a capped glob = %d names, notes %q", strings.Count(got, ",")+1, notes)
	}
}

func TestGrepListsMatchingFilesNewestFirstByDefault(t *testing.T) {
	f := searchFixture(t)
	grep := func(args map[string]any) string {
		t.Helper()
		got, notes := listed(t, f.text(t, "Grep", args))
		if notes != nil {
			t.Fatalf("Grep %v noted %q", args, notes)
		}
		return got
	}
	if got := grep(map[string]any{"pattern": "Hello"}); got != "a.go,d.go" {
		t.Fatalf("files_with_matches = %q", got)
	}
	if got := grep(map[string]any{"pattern": "hello", "-i": true}); got != "a.go,d.go,e.ts,b.txt" {
		t.Fatalf("-i = %q", got)
	}
	if got := grep(map[string]any{"pattern": "hello", "-i": true, "glob": "*.txt"}); got != "b.txt" {
		t.Fatalf("glob = %q", got)
	}
	if got := grep(map[string]any{"pattern": "hello", "-i": true, "glob": "sub/**/*.go"}); got != "d.go" {
		t.Fatalf("a path glob = %q", got)
	}
	if got := grep(map[string]any{"pattern": "hello", "-i": true, "glob": "!sub/**"}); got != "a.go,b.txt" {
		t.Fatalf("a negated path glob = %q", got)
	}
	if got := grep(map[string]any{"pattern": "hello", "-i": true, "glob": "!*.go"}); got != "e.ts,b.txt" {
		t.Fatalf("a negated glob = %q", got)
	}
	if got := grep(map[string]any{"pattern": "package", "type": "go"}); got != "a.go,d.go,c.go" {
		t.Fatalf("type = %q", got)
	}
	got, notes := listed(t, f.text(t, "Grep", map[string]any{"pattern": "hello", "-i": true, "head_limit": 2}))
	if got != "a.go,d.go" || strings.Join(notes, "|") != "[2 of 4 files; raise head_limit for the rest]" {
		t.Fatalf("head_limit = %q %q", got, notes)
	}
	if got := f.text(t, "Grep", map[string]any{"pattern": "nothing matches this"}); got != "No matches." {
		t.Fatalf("no match = %q", got)
	}
	if r := f.call(t, "Grep", map[string]any{"pattern": "x", "output_mode": "files_only"}); !isErr(r) {
		t.Fatalf("an output_mode that is not one: %v", r)
	}
	if r := f.structured(t, "Grep", map[string]any{"pattern": "Hello"}); num(r, "total_count") != 2 {
		t.Fatalf("a script's grep = %v", r)
	}
}

func TestGrepContentAndContext(t *testing.T) {
	f := searchFixture(t)
	mt := filepath.Join(f.cwd, "many.txt")
	grep := func(args map[string]any) string {
		t.Helper()
		args["output_mode"] = "content"
		return f.text(t, "Grep", args)
	}
	if c := grep(map[string]any{"pattern": "hit [12]"}); c != mt+":1:hit 1\n"+mt+":3:hit 2" {
		t.Fatalf("content = %q", c)
	}
	if c := grep(map[string]any{"pattern": "hit 1", "path": "many.txt", "-A": 1}); c != "1:hit 1\n2-miss" {
		t.Fatalf("-A in one file = %q", c)
	}
	if c := grep(map[string]any{"pattern": "hit [25]", "path": "many.txt", "-B": 1, "-n": false}); c != "miss\nhit 2\n--\nhit 4\nhit 5" {
		t.Fatalf("-B without numbers = %q", c)
	}
	if c := grep(map[string]any{"pattern": "miss", "path": "many.txt", "-C": 1}); c != "1-hit 1\n2:miss\n3-hit 2" {
		t.Fatalf("-C = %q", c)
	}
	if c := grep(map[string]any{"pattern": "hit", "path": "many.txt", "head_limit": 2}); c != "1:hit 1\n3:hit 2\n[2 of 5 lines; raise head_limit for the rest]" {
		t.Fatalf("head_limit = %q", c)
	}
	if c := grep(map[string]any{"pattern": `1\nmiss`, "path": "many.txt", "multiline": true}); c != "1:hit 1\n2:miss" {
		t.Fatalf("multiline = %q", c)
	}
	if c := grep(map[string]any{"pattern": "nothing matches this"}); c != "No matches." {
		t.Fatalf("no match = %q", c)
	}
	if c := f.text(t, "Grep", map[string]any{"pattern": "hit", "output_mode": "count"}); c != mt+":5" {
		t.Fatalf("count = %q", c)
	}
	if c := f.text(t, "Grep", map[string]any{"pattern": "(?i)hello", "output_mode": "count", "head_limit": 1}); !strings.HasSuffix(c, ":1\n[1 of 4 files; raise head_limit for the rest]") {
		t.Fatalf("a cut count = %q", c)
	}
	if c := f.text(t, "Grep", map[string]any{"pattern": "nothing matches this", "output_mode": "count"}); c != "No matches." {
		t.Fatalf("no count = %q", c)
	}
	r := f.structured(t, "Grep", map[string]any{"pattern": "hit", "output_mode": "count"})
	counts, _ := r["counts"].([]any)
	if len(counts) != 1 || num(counts[0].(map[string]any), "count") != 5 || num(r, "total_matches") != 5 {
		t.Fatalf("a script's count = %v", r)
	}
	if r := f.structured(t, "Grep", map[string]any{"pattern": "hit", "output_mode": "content", "path": "many.txt", "head_limit": 2}); str(r, "content") != "1:hit 1\n3:hit 2" ||
		r["truncated"] != true || num(r, "matches") != 5 {
		t.Fatalf("a script's content = %v", r)
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// ---- Bash ----

func TestBashOutputAndExitCode(t *testing.T) {
	f := setup(t, nil)
	if got := f.text(t, "Bash", map[string]any{"command": "echo hi", "description": "Say hi"}); got != "hi" {
		t.Fatalf("echo: %q", got)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "printf 'a\\tb\\n'; echo two; exit 3"}); got != "a\tb\ntwo\n[exit code 3]" {
		t.Fatalf("exit 3: %q", got)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "exit 3"}); got != "[exit code 3]" {
		t.Fatalf("exit 3 with no output: %q", got)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "true"}); got != "[no output]" {
		t.Fatalf("no output at all: %q", got)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "echo oops 1>&2"}); got != "oops" {
		t.Fatalf("stderr must be merged into output: %q", got)
	}
	if r := f.structured(t, "Bash", map[string]any{"command": "echo hi; exit 3"}); str(r, "output") != "hi" || num(r, "exit_code") != 3 {
		t.Fatalf("a script's command: %v", r)
	}
}

func TestBashCwdAndExportsPersist(t *testing.T) {
	f := setup(t, nil)
	if err := os.MkdirAll(filepath.Join(f.cwd, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := f.text(t, "Bash", map[string]any{"command": "cd sub"})
	sub := filepath.Join(f.cwd, "sub")
	if got != "[working directory: "+sub+"]" || f.env.State.Cwd() != sub {
		t.Fatalf("cd: result %q, state cwd %q", got, f.env.State.Cwd())
	}
	if got := f.text(t, "Bash", map[string]any{"command": "pwd"}); got != sub {
		t.Fatalf("pwd after cd: %q", got)
	}
	f.text(t, "Bash", map[string]any{"command": "export SOA_T=kept; NOT_EXPORTED=1"})
	if got := f.text(t, "Bash", map[string]any{"command": `echo "[$SOA_T][$NOT_EXPORTED]"`}); got != "[kept][]" {
		t.Fatalf("exports must persist, plain variables must not: %q", got)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "echo up; cd ..; false"}); got != "up\n[exit code 1]\n[working directory: "+f.cwd+"]" {
		t.Fatalf("a cd and a failure: %q", got)
	}
	if r := f.structured(t, "Bash", map[string]any{"command": "cd sub"}); str(r, "cwd") != sub {
		t.Fatalf("a script's cd: %v", r)
	}
}

func TestBashTimeoutsAreMilliseconds(t *testing.T) {
	f := setup(t, nil)
	start := time.Now()
	got := f.text(t, "Bash", map[string]any{"command": "echo before; sleep 30", "timeout": 500})
	if got != "before\n[command timed out after 500ms; exit code 124]" || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %q after %v", got, time.Since(start))
	}
	if r := f.structured(t, "Bash", map[string]any{"command": "sleep 30", "timeout": 300}); num(r, "exit_code") != 124 || str(r, "output") != "[command timed out after 300ms]" {
		t.Fatalf("a script's timeout: %v", r)
	}
	if got := f.text(t, "Bash", map[string]any{"command": "sleep 0.2; echo done", "timeout": 5000}); got != "done" {
		t.Fatalf("a command within its timeout: %q", got)
	}
	if r := f.call(t, "Bash", map[string]any{"command": "true", "timeout": 0}); !isErr(r) {
		t.Fatalf("timeout 0: %v", r)
	}
	if r := f.call(t, "Bash", map[string]any{"command": "true", "timeout": 600_001}); !strings.Contains(str(r, "error"), "run_in_background") {
		t.Fatalf("a timeout over 600000 ms must point at run_in_background: %v", r)
	}
}

func TestBashInterrupt(t *testing.T) {
	f := setup(t, nil)
	c, cancel := context.WithCancel(ctx)
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	got := f.textCtx(t, c, "Bash", map[string]any{"command": "sleep 30"})
	if got != "[command interrupted; exit code 130]" || time.Since(start) > 10*time.Second {
		t.Fatalf("interrupt: %q after %v", got, time.Since(start))
	}
}

func TestBashTruncatesHugeOutputKeepingHeadAndTail(t *testing.T) {
	f := setup(t, nil)
	out := f.text(t, "Bash", map[string]any{"command": `printf 'START'; head -c 200000 /dev/zero | tr '\0' a; printf 'END'`})
	if len(out) > 52_000 || !strings.Contains(out, "\n... [output cut: ") || !strings.HasPrefix(out, "START") || !strings.HasSuffix(out, "END") {
		t.Fatalf("truncated output: %d chars, starts %q, ends %q", len(out), out[:min(10, len(out))], out[max(0, len(out)-10):])
	}
}

func TestBashStdinIsEmpty(t *testing.T) {
	f := setup(t, nil)
	start := time.Now()
	if got := f.text(t, "Bash", map[string]any{"command": `read x; echo "[$x]"`, "timeout": 10_000}); got != "[]" || time.Since(start) > 5*time.Second {
		t.Fatalf("stdin: %q", got)
	}
}

func TestBashRefusesBackgroundingInTheForeground(t *testing.T) {
	f := setup(t, nil)
	for _, cmd := range []string{"sleep 100 &", "nohup sleep 1", "setsid sleep 1"} {
		if r := f.call(t, "Bash", map[string]any{"command": cmd}); !strings.Contains(str(r, "error"), "run_in_background") {
			t.Errorf("%q: %v", cmd, r)
		}
	}
}

func TestBashGoesThroughTheGate(t *testing.T) {
	f := setup(t, nil) // default mode, nobody to ask
	victim := filepath.Join(f.cwd, "victim")
	if err := os.MkdirAll(filepath.Join(victim, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := f.call(t, "Bash", map[string]any{"command": "rm -r victim"})
	if !strings.Contains(str(r, "error"), "BLOCKED") {
		t.Fatalf("a dangerous command with nobody to ask: %v", r)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("a blocked command must not run")
	}
	var asked []approval.Request
	f.env.Gate = approval.NewGate(approval.Default, func(_ context.Context, req approval.Request) (approval.Choice, error) {
		asked = append(asked, req)
		return approval.Once, nil
	}, nil)
	f.text(t, "Bash", map[string]any{"command": "rm -r victim"})
	if len(asked) != 1 || asked[0].Subject != "rm -r victim" {
		t.Fatalf("approver asked %+v", asked)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatal("an approved command must run")
	}
}

func TestBashDoesNotWaitForAGrandchildHoldingThePipe(t *testing.T) {
	f := setup(t, nil)
	start := time.Now()
	got := f.text(t, "Bash", map[string]any{"command": "bash -c 'sleep 30 &'; echo done", "timeout": 60_000})
	if !strings.Contains(got, "done") || time.Since(start) > 10*time.Second {
		t.Fatalf("a leftover child holding stdout must not hang the call: %q after %v", got, time.Since(start))
	}
}

func TestCommandsRunWithTheCommandHome(t *testing.T) {
	f := setup(t, approval.NewGate(approval.Yolo, nil, nil))
	if got := f.text(t, "Bash", map[string]any{"command": "echo \"home=$HOME\""}); !strings.Contains(got, "home="+os.Getenv("HOME")) {
		t.Fatalf("without CommandHome HOME is the daemon's: %q", got)
	}
	// A session's CommandHome is fixed for its life (its environment
	// snapshot keeps HOME from the first command), so a fresh one.
	g := setup(t, approval.NewGate(approval.Yolo, nil, nil))
	g.env.CommandHome = g.cwd
	if got := g.text(t, "Bash", map[string]any{"command": "echo \"home=$HOME\""}); !strings.Contains(got, "home="+g.cwd) {
		t.Fatalf("with CommandHome: %q", got)
	}
	if got := g.text(t, "Bash", map[string]any{"command": "cd /tmp && echo \"home=$HOME\""}); !strings.Contains(got, "home="+g.cwd) {
		t.Fatalf("HOME followed a cd (it stays the working directory): %q", got)
	}
}
