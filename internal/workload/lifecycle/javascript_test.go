// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

type jsFakeProbe struct {
	healthz contract.HTTPProbe
	connect contract.TCPProbe
	fail    bool
}

func (p *jsFakeProbe) Healthz(_ context.Context, q contract.HTTPProbe) (contract.HTTPResult, error) {
	p.healthz = q
	if p.fail {
		return contract.HTTPResult{}, errors.New("private detail")
	}
	return contract.HTTPResult{StatusCode: 200, Match: true}, nil
}
func (p *jsFakeProbe) Connect(_ context.Context, q contract.TCPProbe) (contract.TCPResult, error) {
	p.connect = q
	return contract.TCPResult{Connected: true, Data: []byte("OK")}, nil
}
func (p *jsFakeProbe) Exec(context.Context, contract.ExecProbe) (contract.ExecResult, error) {
	return contract.ExecResult{Exited: true, ExitCode: 3, Stdout: []byte{1, 2}}, nil
}
func (p *jsFakeProbe) File(context.Context, contract.FileProbe) (contract.FileResult, error) {
	return contract.FileResult{Exists: true, Match: true, Kind: "file", Mode: 0o644}, nil
}
func (p *jsFakeProbe) Dependency(context.Context, contract.DependencyProbe) (contract.DependencyResult, error) {
	return contract.DependencyResult{Status: contract.Pass, Generation: 1, Revision: 2}, nil
}

func jsTestRequest(deadline time.Duration) contract.Request {
	d := strings.Repeat("ab", 32)
	return contract.Request{Schema: 1, RunID: d, Cluster: d, Tenant: "acme", App: "web", Checker: "ready", SourceDigest: d, Phase: contract.Readiness,
		Targets:    []contract.Target{{Service: "web", TaskKey: "web/1", NativeID: "n1", Owner: d, OwnerBoot: d, Generation: 1, Revision: 1}},
		Parameters: map[string]string{"path": "/healthz"}, DeadlineUnixMilli: time.Now().Add(deadline).UnixMilli()}
}

var jsTestPolicy = ExecutionPolicy{MemoryBytes: 32 << 20, OutputBytes: 1 << 10}

func runJS(t *testing.T, src string, probe contract.Probe, deadline time.Duration) (contract.Result, error, string) {
	t.Helper()
	var out bytes.Buffer
	r, err := evaluateJavaScript(context.Background(), []byte(src), jsTestRequest(deadline), jsTestPolicy, probe, &out)
	return r, err, out.String()
}

func TestJavaScriptCheckUsesProbesAndRequest(t *testing.T) {
	p := &jsFakeProbe{}
	r, err, out := runJS(t, `
export default async function check(req, probe) {
  console.log("phase", req.phase, req.targets[0].service);
  const h = await probe.healthz({ service: req.targets[0].service, port: 8080, path: req.parameters.path, expect: [200] });
  const c = await probe.connect({ service: "web", port: 6379, send: "PING\r\n", readBytes: 2 });
  const e = await probe.exec({ service: "web", argv: ["true"] });
  const f = await probe.file({ service: "web", path: "/etc/x", kind: "file" });
  const d = await probe.dependency({ service: "db", condition: "ready" });
  const data = String.fromCharCode(...c.data);
  if (!h.match || data !== "OK" || e.exitCode !== 3 || e.stdout.length !== 2 || !f.exists || f.mode !== 0o644 || d.status !== "pass") {
    return { status: "fail", reason: "probe-mismatch" };
  }
  return { status: "pass" };
}`, p, 10*time.Second)
	if err != nil || r.Status != contract.Pass || r.Reason != "pass" {
		t.Fatalf("result %+v err %v out %q", r, err, out)
	}
	if p.healthz.Path != "/healthz" || p.healthz.Port != 8080 || len(p.healthz.ExpectedStatus) != 1 || string(p.connect.Request) != "PING\r\n" || p.connect.ReadBytes != 2 {
		t.Fatalf("probe queries %+v %+v", p.healthz, p.connect)
	}
	if !strings.Contains(out, "phase readiness web") {
		t.Fatalf("console output %q", out)
	}
}

func TestJavaScriptFailuresAreUnknown(t *testing.T) {
	cases := map[string]string{
		"throws":     `export default async function check() { throw new Error("secret"); }`,
		"bad-result": `export default async function check() { return { status: "maybe" }; }`,
		"no-default": `export const x = 1;`,
		"extra-key":  `export default async function check() { return { status: "pass", leak: 1 }; }`,
		"loop":       `export default async function check() { for (;;) {} }`,
		"memory":     `export default async function check() { const b = new ArrayBuffer(512 * 1024 * 1024); return { status: "pass" }; }`,
		"output":     `export default async function check() { console.log("x".repeat(4096)); return { status: "pass" }; }`,
		"exit":       `export default async function check() { globalThis.std?.exit?.(3); return { status: std === undefined ? "pass" : "fail" }; }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			r, err, _ := runJS(t, src, &jsFakeProbe{}, 2*time.Second)
			if r.Status != contract.Unknown || err == nil {
				t.Fatalf("result %+v err %v", r, err)
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("took %s", time.Since(start))
			}
		})
	}
}

func TestJavaScriptProbeErrorIsAPrivateException(t *testing.T) {
	r, err, _ := runJS(t, `export default async function check(req, probe) {
  try { await probe.healthz({ service: "web", port: 80 }); } catch (e) { return { status: "fail", reason: e.message }; }
  return { status: "pass" };
}`, &jsFakeProbe{fail: true}, 5*time.Second)
	if err != nil || r.Status != contract.Fail || r.Reason != "probe-healthz-failed" {
		t.Fatalf("result %+v err %v", r, err)
	}
}

func TestJavaScriptHasNoHostAccess(t *testing.T) {
	r, err, out := runJS(t, `export default async function check() {
  const names = ["std", "os", "bjson", "__sfc_probe"].filter((n) => globalThis[n] !== undefined);
  console.log(names.join(","));
  return { status: names.length === 0 ? "pass" : "fail" };
}`, &jsFakeProbe{}, 5*time.Second)
	if err != nil || r.Status != contract.Pass {
		t.Fatalf("result %+v err %v out %q", r, err, out)
	}
}

func TestCheckJavaScript(t *testing.T) {
	ok := `export default async function check(req, probe) { return { status: "pass" }; }`
	if err := CheckJavaScript(context.Background(), []byte(ok), 0); err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{
		"syntax":     "export default async function check( {\n",
		"no-default": `export function check() {}`,
		"import":     "const a = 1;\nimport x from \"sfc:util\";\nexport default async function check() {}",
		"dynamic":    `export default async function check() { await import("qjs:os"); }`,
		"empty":      ``,
	} {
		err := CheckJavaScript(context.Background(), []byte(src), 0)
		var se *SourceError
		if !errors.As(err, &se) {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "import" && (se.Line != 2 || se.Column != 1 || !strings.Contains(se.Message, "module-not-supported")) {
			t.Fatalf("import place %+v", se)
		}
		if name == "syntax" && se.Line == 0 {
			t.Fatalf("syntax place %+v", se)
		}
	}
	topLevel := "throw new Error(\"put must not run this\");\nfor (;;) {}\n" + ok
	if err := CheckJavaScript(context.Background(), []byte(topLevel), 0); err != nil {
		t.Fatal("put ran top-level code", err)
	}
	if err := CheckJavaScript(context.Background(), []byte(ok), 10); err == nil {
		t.Fatal("over the size limit")
	}
}

func TestImportWordSkipsLongerNames(t *testing.T) {
	if _, _, found := importWord([]byte(`const important = reimport_x + imports;`)); found {
		t.Fatal("not the word import")
	}
}
