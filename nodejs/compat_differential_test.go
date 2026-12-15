package nodejs_test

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

	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestDifferentialNodeVsGojaNodeModulesCompatibility(t *testing.T) {
	contractPath, err := filepath.Abs(filepath.Join("testdata", "node-compat-contract.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	contractSrc, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read Node compatibility contract: %v", err)
	}

	bundle := append([]byte(nil), contractSrc...)
	bundle = append(bundle, []byte(`
		globalThis.__PB_SSR__ = {
			run() {
				return globalThis.__NODE_COMPAT_CONTRACT__.run();
			},
		};
	`)...)
	rt := runtime.New(runtime.Config{
		Bundle:  runtime.BundleBytes("node-compat-contract.cjs", bundle),
		Modules: []runtime.Module{nodejs.New(nodejs.Options{})},
	})
	defer rt.Close()

	raw, err := rt.Call(t.Context(), "run")
	if err != nil {
		t.Fatalf("Goja Node compatibility contract failed: %v", err)
	}
	var gojaRes map[string]any
	if err := json.Unmarshal(raw, &gojaRes); err != nil {
		t.Fatalf("unmarshal Goja output: %v\nraw: %s", err, raw)
	}
	for _, key := range []string{"buffer", "util", "url"} {
		if _, ok := gojaRes[key]; !ok {
			t.Fatalf("Goja contract missing section %q", key)
		}
	}

	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary not available in PATH; skipping Node-vs-Goja differential comparison")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	harness := `
		const contract = require(process.argv[1]);
		process.stdout.write(JSON.stringify(contract.run()));
	`
	cmd := exec.CommandContext(ctx, nodePath, "-e", harness, contractPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node compatibility contract failed: %v\nstderr: %s", err, stderr.String())
	}
	var nodeRes map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &nodeRes); err != nil {
		t.Fatalf("unmarshal Node output: %v\nraw: %s", err, stdout.String())
	}
	if !reflect.DeepEqual(gojaRes, nodeRes) {
		gojaJSON, _ := json.MarshalIndent(gojaRes, "", "  ")
		nodeJSON, _ := json.MarshalIndent(nodeRes, "", "  ")
		t.Fatalf("pbssr/nodejs output differs from Node:\nGoja:\n%s\nNode:\n%s", gojaJSON, nodeJSON)
	}
}
