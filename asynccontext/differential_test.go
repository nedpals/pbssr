package asynccontext_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/runtime"
)

func runContractInGoja(t *testing.T, contractSrc []byte) map[string]any {
	t.Helper()
	bundle := append([]byte(nil), contractSrc...)
	bundle = append(bundle, []byte(`
		globalThis.__PB_SSR__ = {
			run() {
				return globalThis.__ALS_CONTRACT__.runAll(globalThis.AsyncLocalStorage);
			},
		};
	`)...)

	rt := runtime.New(runtime.Config{
		Bundle:  runtime.BundleBytes("als_contract.cjs", bundle),
		Modules: []runtime.Module{asynccontext.New()},
	})
	t.Cleanup(func() { _ = rt.Close() })

	raw, err := rt.Call(t.Context(), "run")
	if err != nil {
		t.Fatalf("Goja contract failed: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal Goja contract output: %v\nraw: %s", err, raw)
	}
	return got
}

func runContractInNode(t *testing.T, contractPath string) map[string]any {
	t.Helper()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary not available in PATH; skipping Node-vs-Goja differential comparison")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	harness := `
		const { AsyncLocalStorage } = require('node:async_hooks');
		const contract = require(process.argv[1]);
		contract.runAll(AsyncLocalStorage).then(
			(res) => { process.stdout.write(JSON.stringify(res)); },
			(err) => { console.error(err); process.exit(1); }
		);
	`
	cmd := exec.CommandContext(ctx, nodePath, "-e", harness, contractPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node contract failed: %v\nstderr: %s\nstdout: %s", err, stderr.String(), stdout.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal Node contract output: %v\nraw: %s", err, stdout.String())
	}
	return got
}

func TestDifferentialNodeVsGojaContract(t *testing.T) {
	contractPath, err := filepath.Abs(filepath.Join("testdata", "als_contract.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	contractSrc, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read contract suite: %v", err)
	}

	gojaRes := runContractInGoja(t, contractSrc)
	// Always validate Goja produced all expected contract cases, even if Node is skipped.
	wantCases := []string{
		"outside_undefined",
		"validation_errors",
		"sync_run_and_args",
		"falsy_and_undefined_shadowing",
		"nested_sync_throw",
		"async_await_and_promises",
		"async_rejection_restoration",
		"promise_all_independent_branches",
		"multiple_instances",
		"timers_and_microtasks",
		"message_channel",
		"external_promise_resolution",
	}
	for _, k := range wantCases {
		if _, ok := gojaRes[k]; !ok {
			t.Fatalf("Goja contract missing case %q", k)
		}
	}

	nodeRes := runContractInNode(t, contractPath)
	for _, k := range wantCases {
		if !reflect.DeepEqual(gojaRes[k], nodeRes[k]) {
			gojaJSON, _ := json.MarshalIndent(gojaRes[k], "", "  ")
			nodeJSON, _ := json.MarshalIndent(nodeRes[k], "", "  ")
			t.Errorf("case %q mismatch between Goja and Node:\nGoja:\n%s\nNode:\n%s", k, gojaJSON, nodeJSON)
		}
	}
	if !reflect.DeepEqual(gojaRes, nodeRes) {
		t.Fatalf("overall Node-vs-Goja contract outputs differ")
	}
}
