// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fastschema/qjs"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// ErrJavaScript is a lifecycle JavaScript check that did not produce a valid
// result. The script's own text (exceptions, stack) is private and never part
// of the public Result.
var ErrJavaScript = errors.New("lifecycle javascript checker failed")

// ErrModuleNotSupported is a script that imports a module. Only one file is
// accepted until modules are taken (devel/proposals/lifecycle-js-quickjs.md).
var ErrModuleNotSupported = errors.New("module-not-supported")

// MaxJavaScriptBytes is the hard ceiling of one script source; a tenant
// policy may set a lower one.
const MaxJavaScriptBytes = 256 << 10

// JavaScript runs on QuickJS compiled to WebAssembly (fastschema/qjs on
// wazero), a fresh runtime per run. The WebAssembly sandbox is the boundary:
// no host directory (an absent mount), no network, no environment, stdout
// and stderr go to the bounded diagnostic writer. The script meets the
// outside only through the probe object.

// ModuleResolver maps an `import "sfc:<name>"` to the source pinned with the
// script revision. None is implemented yet: every import is refused.
type ModuleResolver interface {
	Module(name string) ([]byte, error)
}

// noModules is the resolver in use: every import is module-not-supported.
type noModules struct{}

func (noModules) Module(string) ([]byte, error) { return nil, ErrModuleNotSupported }

var (
	jsRootOnce sync.Once
	jsRoot     string
	jsRootErr  error
)

// javaScriptRoot is a directory path that never exists: its parent is a
// private empty directory, so the WebAssembly file system the runtime mounts
// is empty and nothing can be created in it (sfcd may run as root, so a
// read-only mode bit would not hold).
func javaScriptRoot() (string, error) {
	jsRootOnce.Do(func() {
		dir, err := os.MkdirTemp("", "sfc-lifecycle-js-")
		if err != nil {
			jsRootErr = err
			return
		}
		jsRoot = filepath.Join(dir, "absent")
	})
	return jsRoot, jsRootErr
}

// SourceError is a script refused before it runs, with the 1-based place.
type SourceError struct {
	Line, Column int
	Message      string
}

func (e *SourceError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message)
	}
	return e.Message
}

// CheckJavaScript is the put-time check: bounded UTF-8 text without NUL, no
// module import, valid module syntax and a default export. It compiles
// only: no top-level code runs at put.
func CheckJavaScript(ctx context.Context, source []byte, limit int) error {
	if limit <= 0 || limit > MaxJavaScriptBytes {
		limit = MaxJavaScriptBytes
	}
	if len(source) == 0 || len(source) > limit {
		return &SourceError{Message: fmt.Sprintf("source must be 1 to %d bytes", limit)}
	}
	if !utf8.Valid(source) || strings.IndexByte(string(source), 0) >= 0 {
		return &SourceError{Message: "source must be UTF-8 text without NUL"}
	}
	if line, column, ok := importWord(source); ok {
		return &SourceError{Line: line, Column: column, Message: ErrModuleNotSupported.Error() + ": import is not accepted yet"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var checkErr error
	err := withJavaScript(ctx, "", 0, 32<<20, io.Discard, func(c *qjs.Context) error {
		if _, err := c.Compile(jsScriptName, qjs.Code(string(source)), qjs.TypeModule()); err != nil {
			checkErr = javaScriptSyntax(err)
		}
		return nil
	})
	if err != nil {
		return &SourceError{Message: "source could not be checked"}
	}
	if checkErr == nil && !defaultExport.Match(source) {
		checkErr = &SourceError{Message: "the script must `export default async function check(req, probe)`"}
	}
	return checkErr
}

// defaultExport is a text check: compiling does not run the module, so the
// exported value's type is only known at run time (a non-function default
// export is then check-error, Unknown).
var defaultExport = regexp.MustCompile(`\bexport\s+default\b|\bas\s+default\b`)

// importWord finds the word `import` anywhere in source (strings and
// comments included: a lexer cannot tell a regular expression from a
// division without parsing, and eval would hide a dynamic import anyway).
// It is the contract check; the sandbox, not this scan, is the boundary.
func importWord(source []byte) (line, column int, found bool) {
	word := func(b byte) bool {
		return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
	}
	s := string(source)
	for i := 0; ; {
		j := strings.Index(s[i:], "import")
		if j < 0 {
			return 0, 0, false
		}
		at := i + j
		end := at + len("import")
		if (at == 0 || !word(s[at-1])) && (end == len(s) || !word(s[end])) {
			line = 1 + strings.Count(s[:at], "\n")
			column = 1 + utf8.RuneCountInString(s[strings.LastIndexByte(s[:at], '\n')+1:at])
			return line, column, true
		}
		i = end
	}
}

// javaScriptSyntax turns a QuickJS compile error into a SourceError with
// the script's own line and column when the message carries them.
func javaScriptSyntax(err error) error {
	msg := err.Error()
	out := &SourceError{Message: "syntax error"}
	if i := strings.Index(msg, jsScriptName+":"); i >= 0 {
		var line, column int
		if n, _ := fmt.Sscanf(msg[i+len(jsScriptName)+1:], "%d:%d", &line, &column); n >= 1 {
			out.Line, out.Column = line, max(column, 1)
		}
	}
	first := strings.TrimSpace(strings.SplitN(msg, "\n", 2)[0])
	for _, prefix := range []string{"JS_Eval failed:", "JS_Load failed:"} {
		first = strings.TrimSpace(strings.TrimPrefix(first, prefix))
	}
	if strings.HasPrefix(first, "SyntaxError") || strings.HasPrefix(first, "ReferenceError") || strings.HasPrefix(first, "TypeError") {
		if len(first) > 200 {
			first = first[:200]
		}
		out.Message = first
	}
	return out
}

const (
	jsScriptName = "check.js"
	jsEntryName  = "sfc-entry.js"
	// jsEntry is sfcd's own module: it takes the script's default export.
	jsEntry = `import check from "check.js"; globalThis.__sfc_check = check;`
	// jsPrelude runs before the script loads. It removes the QuickJS std/os
	// globals and wraps the one synchronous host function into the probe
	// object; the host function itself is not left reachable. Only the
	// globals go: import("qjs:std") / import("qjs:os") still load, so the
	// boundary is WASI (no preopened directory, no network), not this list.
	jsPrelude = `(() => {
  "use strict";
  for (const name of ["std", "os", "bjson"]) delete globalThis[name];
  const host = globalThis.__sfc_probe;
  delete globalThis.__sfc_probe;
  const bytes = (v) => v === undefined || v === null ? [] : (typeof v === "string" ? Array.from(unescape(encodeURIComponent(v)), (c) => c.charCodeAt(0)) : Array.from(v));
  const call = (kind, query) => {
    const answer = JSON.parse(host(kind, JSON.stringify(query ?? {})));
    if (answer.error) throw new Error(answer.error);
    return answer.value;
  };
  const probe = Object.freeze({
    healthz: async (q = {}) => call("healthz", q),
    connect: async (q = {}) => { const r = call("connect", { ...q, send: bytes(q.send) }); return { connected: r.connected, data: Uint8Array.from(r.data) }; },
    exec: async (q = {}) => { const r = call("exec", q); return { exited: r.exited, exitCode: r.exitCode, stdout: Uint8Array.from(r.stdout), truncated: r.truncated }; },
    file: async (q = {}) => call("file", q),
    dependency: async (q = {}) => call("dependency", q),
    resolve: async (q = {}) => call("resolve", q),
  });
  Object.defineProperty(globalThis, "__sfc_probe_object", { value: probe });
})();`
	// jsRun calls the default export and returns its result as JSON.
	jsRun = `(async () => {
  const check = globalThis.__sfc_check;
  delete globalThis.__sfc_check;
  if (typeof check !== "function") throw new TypeError("no default export function");
  const result = await check(JSON.parse(globalThis.__sfc_request), globalThis.__sfc_probe_object);
  return JSON.stringify(result ?? null);
})()`
)

// withJavaScript runs f on a fresh runtime with a memory limit and the
// bounded output writer, and turns every panic of the binding (a closed
// module after the deadline, exit) into an error.
// withJavaScript runs f in a fresh runtime once the node's JavaScript budget
// has room for it (js_budget.go); tenant and max (its MaxConcurrent) are ""
// and 0 for a run no tenant owns.
func withJavaScript(ctx context.Context, tenant string, max int, memory int64, output io.Writer, f func(*qjs.Context) error) (err error) {
	root, err := javaScriptRoot()
	if err != nil {
		return err
	}
	release, err := nodeJavaScript.acquire(ctx, tenant, max, memory)
	if err != nil {
		return err
	}
	defer release()
	defer func() {
		if recover() != nil {
			err = errors.Join(ErrJavaScript, ctx.Err())
		}
	}()
	rt, err := qjs.New(qjs.Option{CWD: root, Context: ctx, CloseOnContextDone: true, MemoryLimit: int(memory), MaxStackSize: 1 << 20, Stdout: output, Stderr: output})
	if err != nil {
		return err
	}
	defer func() {
		defer func() { _ = recover() }()
		rt.Close()
	}()
	return f(rt.Context())
}

// jsRequest is the request a script sees (lowerCamel names of lifecycle/v1).
type jsRequest struct {
	RunID      string            `json:"runId"`
	Phase      contract.Phase    `json:"phase"`
	Tenant     string            `json:"tenant"`
	App        string            `json:"app"`
	Checker    string            `json:"checker"`
	Targets    []jsTarget        `json:"targets"`
	Parameters map[string]string `json:"parameters"`
	Deadline   int64             `json:"deadline"`
	Exit       *jsExit           `json:"exit,omitempty"`
}

type jsExit struct {
	Code        int   `json:"code"`
	OOMKilled   bool  `json:"oomKilled"`
	UptimeMs    int64 `json:"uptimeMs"`
	Attempt     int   `json:"attempt"`
	FirstExitAt int64 `json:"firstExitAt"`
}

type jsTarget struct {
	Service    string `json:"service"`
	TaskKey    string `json:"taskKey"`
	Generation uint64 `json:"generation"`
	Revision   uint64 `json:"revision"`
	StartedAt  string `json:"startedAt,omitempty"`
}

func javaScriptRequest(r contract.Request) jsRequest {
	out := jsRequest{RunID: r.RunID, Phase: r.Phase, Tenant: r.Tenant, App: r.App, Checker: r.Checker, Parameters: map[string]string{}, Deadline: r.DeadlineUnixMilli, Targets: []jsTarget{}}
	for k, v := range r.Parameters {
		out.Parameters[k] = v
	}
	if x := r.Exit; x != nil {
		out.Exit = &jsExit{Code: x.Code, OOMKilled: x.OOMKilled, UptimeMs: x.UptimeMilli, Attempt: x.Attempt, FirstExitAt: x.FirstExitAtMilli}
	}
	for _, t := range r.Targets {
		out.Targets = append(out.Targets, jsTarget{Service: t.Service, TaskKey: t.TaskKey, Generation: t.Generation, Revision: t.Revision, StartedAt: t.StartedAt})
	}
	return out
}

// jsProbeQuery is every probe's JavaScript argument; each probe reads its
// own fields.
type jsProbeQuery struct {
	Service   string   `json:"service"`
	Port      uint16   `json:"port"`
	Path      string   `json:"path"`
	Method    string   `json:"method"`
	TLS       bool     `json:"tls"`
	Expect    []int    `json:"expect"`
	MaxBytes  int      `json:"maxBytes"`
	Send      []int    `json:"send"`
	ReadBytes int      `json:"readBytes"`
	Argv      []string `json:"argv"`
	Kind      string   `json:"kind"`
	Digest    string   `json:"digest"`
	Condition string   `json:"condition"`
	App       string   `json:"app"`
	Name      string   `json:"name"`
}

func intsToBytes(v []int) ([]byte, bool) {
	out := make([]byte, len(v))
	for i, n := range v {
		if n < 0 || n > 255 {
			return nil, false
		}
		out[i] = byte(n)
	}
	return out, true
}

func bytesToInts(v []byte) []int {
	out := make([]int, len(v))
	for i, b := range v {
		out[i] = int(b)
	}
	return out
}

// javaScriptProbe answers one host probe call. Probe errors reach the script
// as an exception with a fixed code; their text stays private.
func javaScriptProbe(ctx context.Context, probe contract.Probe, kind, raw string) string {
	answer := func(value any, err error) string {
		if err != nil {
			out, _ := json.Marshal(map[string]string{"error": "probe-" + kind + "-failed"})
			return string(out)
		}
		out, _ := json.Marshal(map[string]any{"value": value})
		return string(out)
	}
	var q jsProbeQuery
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil {
		return answer(nil, ErrJavaScript)
	}
	switch kind {
	case "healthz":
		r, err := probe.Healthz(ctx, contract.HTTPProbe{Service: q.Service, Path: q.Path, Method: q.Method, Port: q.Port, TLS: q.TLS, ExpectedStatus: q.Expect, MaxBytes: q.MaxBytes})
		return answer(map[string]any{"statusCode": r.StatusCode, "match": r.Match}, err)
	case "connect":
		send, ok := intsToBytes(q.Send)
		if !ok {
			return answer(nil, ErrJavaScript)
		}
		r, err := probe.Connect(ctx, contract.TCPProbe{Service: q.Service, App: q.App, Name: q.Name, Port: q.Port, Request: send, ReadBytes: q.ReadBytes})
		return answer(map[string]any{"connected": r.Connected, "data": bytesToInts(r.Data)}, err)
	case "exec":
		r, err := probe.Exec(ctx, contract.ExecProbe{Service: q.Service, Argv: q.Argv, MaxBytes: q.MaxBytes})
		return answer(map[string]any{"exited": r.Exited, "exitCode": r.ExitCode, "stdout": bytesToInts(r.Stdout), "truncated": r.Truncated}, err)
	case "file":
		r, err := probe.File(ctx, contract.FileProbe{Service: q.Service, Path: q.Path, Kind: q.Kind, ContentDigest: q.Digest, MaxBytes: q.MaxBytes})
		return answer(map[string]any{"exists": r.Exists, "match": r.Match, "kind": r.Kind, "mode": r.Mode}, err)
	case "dependency":
		r, err := probe.Dependency(ctx, contract.DependencyProbe{Service: q.Service, Condition: q.Condition})
		return answer(map[string]any{"status": r.Status, "generation": r.Generation, "revision": r.Revision}, err)
	case "resolve":
		resolver, ok := probe.(contract.Resolver)
		if !ok {
			return answer(nil, ErrJavaScript)
		}
		r, err := resolver.Resolve(ctx, contract.ResolveProbe{App: q.App, Service: q.Service, Name: q.Name})
		return answer(map[string]any{"found": r.Found}, err)
	}
	return answer(nil, ErrJavaScript)
}

// evaluateJavaScript runs one check on a fresh runtime and reports its
// result. Exceptions, the deadline, the memory limit, too much output and a
// malformed result are all Unknown (with ErrJavaScript), as for interpreted
// Go before. It never starts or stops a container.
func evaluateJavaScript(ctx context.Context, source []byte, request contract.Request, execution ExecutionPolicy, probe contract.Probe, diagnostic io.Writer) (contract.Result, error) {
	unknown := func(reason string) contract.Result {
		return contract.Result{Schema: contract.Schema, Status: contract.Unknown, Reason: reason}
	}
	if ctx == nil || probe == nil || len(source) == 0 || len(source) > MaxJavaScriptBytes || ValidateRequest(request) != nil || execution.MemoryBytes <= 0 {
		return unknown("invalid-check"), ErrJavaScript
	}
	if _, _, imports := importWord(source); imports {
		return unknown(ErrModuleNotSupported.Error()), ErrModuleNotSupported
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(request.DeadlineUnixMilli))
	defer cancel()
	if ctx.Err() != nil {
		return unknown("deadline-expired"), ctx.Err()
	}
	if diagnostic == nil {
		diagnostic = io.Discard
	}
	output := &checkerDiagnostic{out: diagnostic, remaining: execution.OutputBytes}
	requestJSON, err := json.Marshal(javaScriptRequest(request))
	if err != nil {
		return unknown("invalid-check"), ErrJavaScript
	}
	var raw string
	runErr := withJavaScript(ctx, request.Tenant, execution.MaxConcurrent, execution.MemoryBytes, output, func(c *qjs.Context) error {
		c.SetFunc("__sfc_probe", func(this *qjs.This) (*qjs.Value, error) {
			args := this.Args()
			if len(args) != 2 || !args[0].IsString() || !args[1].IsString() {
				return this.Context().NewString(`{"error":"probe-invalid"}`), nil
			}
			return this.Context().NewString(javaScriptProbe(ctx, probe, args[0].String(), args[1].String())), nil
		})
		c.Global().SetPropertyStr("__sfc_request", c.NewString(string(requestJSON)))
		for _, step := range []struct {
			name, code string
			module     bool
		}{{"sfc-prelude.js", jsPrelude, false}} {
			opts := []qjs.EvalOptionFunc{qjs.Code(step.code)}
			if step.module {
				opts = append(opts, qjs.TypeModule())
			}
			v, err := c.Eval(step.name, opts...)
			if err != nil {
				return err
			}
			v.Free()
		}
		if _, err := c.Load(jsScriptName, qjs.Code(string(source)), qjs.TypeModule()); err != nil {
			return err
		}
		v, err := c.Eval(jsEntryName, qjs.Code(jsEntry), qjs.TypeModule())
		if err != nil {
			return err
		}
		v.Free()
		value, err := c.Eval("sfc-run.js", qjs.Code(jsRun))
		if err != nil {
			return err
		}
		defer value.Free()
		if value.IsPromise() { // the binding already runs the job queue on eval
			awaited, err := value.Await()
			if err != nil {
				return err
			}
			defer awaited.Free()
			value = awaited
		}
		if !value.IsString() {
			return ErrJavaScript
		}
		raw = value.String()
		return nil
	})
	if errors.Is(runErr, ErrJavaScriptBusy) {
		return unknown("check-busy"), errors.Join(ErrJavaScript, runErr)
	}
	if ctx.Err() != nil {
		return unknown("deadline-expired"), errors.Join(ErrJavaScript, ctx.Err())
	}
	if runErr != nil {
		return unknown("check-error"), errors.Join(ErrJavaScript, runErr)
	}
	if output.exceeded() {
		return unknown("output-exceeded"), ErrJavaScript
	}
	var got struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&got) != nil {
		return unknown("invalid-result"), ErrJavaScript
	}
	if got.Reason == "" {
		got.Reason = got.Status // reason is optional in JavaScript
	}
	result := contract.Result{Schema: contract.Schema, Status: contract.Status(got.Status), Reason: got.Reason}
	if ValidateResult(result) != nil {
		return unknown("invalid-result"), ErrJavaScript
	}
	return result, nil
}
