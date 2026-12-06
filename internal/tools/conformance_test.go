package tools

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ADR077 section 1 (generic HTTP connector conformance with V3 spec 40). The behaviour of each
// configuration item is tested where it is implemented (see the conformance table in
// docs/migration/M17_IMPLEMENTATION_REPORT.md); these tests close the gaps the comparison found.

// Cloud metadata endpoints stay refused for an endpoint declared internal in a process that opted
// into internal networks: the opt-in never reaches them. Negative control: an ordinary private
// address is reachable under the same opt-in.
func TestCloudMetadataIsRefusedEvenUnderTheInternalOptIn(t *testing.T) {
	for _, ip := range []string{"169.254.169.254", "169.254.170.2", "fd00:ec2::254", "100.100.100.200", "168.63.129.16", "192.0.0.192", "::ffff:169.254.169.254"} {
		t.Run(ip, func(t *testing.T) {
			h := newHarness(t)
			prod := h.server(reply(201, okWrite))
			def := writeDefinition("api.example.com", prod.port, "sandbox.example.com", prod.port+1)
			def.Connector.Network = "internal"
			h.resolver.answer("api.example.com", ip)
			assertResult(t, h.run(def, ModeLive, KindSend, testKey, writeInputs()), Failed, ClassBlocked, false, 0)
			if prod.conns.Load() != 0 {
				t.Fatal("connected to a metadata address")
			}
		})
	}
	h := newHarness(t)
	prod := h.server(reply(201, okWrite))
	def := writeDefinition("api.example.com", prod.port, "sandbox.example.com", prod.port+1)
	def.Connector.Network = "internal"
	h.resolver.answer("api.example.com", "127.0.0.1")
	assertResult(t, h.run(def, ModeLive, KindSend, testKey, writeInputs()), Success, ClassOK, false, 201)
}

// outboundClient matches code that can open an outbound HTTP connection by itself.
var outboundClient = regexp.MustCompile(`http\.Client\{|http\.Transport\{|http\.DefaultClient|http\.DefaultTransport|http\.(Get|Post|PostForm|Head)\(|net\.Dial\(|net\.DialTimeout\(|tls\.Dial\(`)

// Every tool call passes the Tool Gateway: the only non-test code that builds a tools.Request and
// calls an Executor is the workflow tool step (after its tools.invoke and workflows.activity SQL
// decisions), the only Executor is *Gateway, and the only outbound HTTP clients in the module are
// the gateway's own, the separately governed AI provider (ADR104) and OIDC sign-in (ADR039),
// the synthetic load CLI restricted to literal loopback (ADR078), and the public
// Framework application client for caller-configured API endpoints (ADR081).
// A new client anywhere else fails this test until it is reviewed.
func TestEveryToolCallGoesThroughTheGateway(t *testing.T) {
	root := filepath.Join("..", "..")
	clients, requests, executors := map[string]bool{}, map[string]bool{}, map[string]bool{}
	executeMethod := regexp.MustCompile(`\) Execute\(ctx context\.Context, r Request\) `)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			// .local holds the pinned Go toolchain and module cache (gitignored, not
			// repository code), as .tmp holds scratch files.
			case "node_modules", ".git", ".tmp", ".local", "apps", "docs", "tests":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		text := string(raw)
		if outboundClient.MatchString(text) {
			clients[rel] = true
		}
		if strings.Contains(text, "tools.Request{") || strings.Contains(text, "Tools.Execute(") {
			requests[rel] = true
		}
		if executeMethod.MatchString(text) {
			executors[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expect := func(what string, got map[string]bool, want ...string) {
		t.Helper()
		names := []string{}
		for name := range got {
			names = append(names, name)
		}
		sort.Strings(names)
		sort.Strings(want)
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: found %v, reviewed %v", what, names, want)
		}
	}
	// Negative control: the scan is not vacuous, it finds the reviewed sites.
	expect("outbound HTTP clients", clients, "cmd/loadgen/client.go", "fwclient/batches.go", "internal/ai/provider_http.go", "internal/identity/login.go", "internal/tools/executor.go")
	expect("tool request sites", requests, "internal/runtime/workflow/tool_step.go")
	expect("tool executors", executors, "internal/tools/executor.go")
}
