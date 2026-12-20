package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

func variantNames(variants []matched.Variant) string {
	names := make([]string, len(variants))
	for i, variant := range variants {
		names[i] = variant.Name
	}
	return strings.Join(names, ",")
}

func startPBSSRStack(opts options, variants []matched.Variant, mode string) (*processStack, error) {
	cmd := exec.Command(opts.pbssrBin,
		"-addr", "127.0.0.1:0",
		"-mode", mode,
		"-bundles", filepath.Join(opts.fixturesDir, "dist"),
		"-variants", variantNames(variants),
	)
	cmd.Dir = opts.fixturesDir
	cmd.Env = appendEnv("GOMAXPROCS=" + strconv.Itoa(opts.gomaxprocs))
	proc, err := startProcess("pbssr-"+mode, cmd)
	if err != nil {
		return nil, err
	}
	return &processStack{processes: []*procHandle{proc}, baseURL: proc.url}, nil
}

func startGoTemplateStack(opts options) (*processStack, error) {
	if opts.goTemplateBin == "" {
		return nil, fmt.Errorf("-go-template-bin is required for go-template mode")
	}
	cmd := exec.Command(opts.goTemplateBin, "-addr", "127.0.0.1:0")
	cmd.Dir = opts.fixturesDir
	cmd.Env = appendEnv("GOMAXPROCS=" + strconv.Itoa(opts.gomaxprocs))
	proc, err := startProcess("go-template", cmd)
	if err != nil {
		return nil, err
	}
	return &processStack{processes: []*procHandle{proc}, baseURL: proc.url}, nil
}

func startNodeStack(opts options, variants []matched.Variant, cache, fresh bool) (*processStack, error) {
	apiCmd := exec.Command(opts.apiBin, "-addr", "127.0.0.1:0")
	apiCmd.Dir = opts.fixturesDir
	apiCmd.Env = appendEnv("GOMAXPROCS=" + strconv.Itoa(opts.gomaxprocs))
	apiProc, err := startProcess("go-api", apiCmd)
	if err != nil {
		return nil, err
	}
	nodeArgs := []string{
		opts.sidecarScript,
		"--api-url", apiProc.url,
		"--port", "0",
		"--variants", variantNames(variants),
	}
	if cache {
		nodeArgs = append(nodeArgs, "--cache")
	}
	if fresh {
		nodeArgs = append(nodeArgs, "--fresh")
	}
	nodeCmd := exec.Command(opts.nodeBin, nodeArgs...)
	nodeCmd.Dir = opts.fixturesDir
	nodeCmd.Env = appendEnv("NODE_ENV=production", "GOMAXPROCS="+strconv.Itoa(opts.gomaxprocs))
	nodeProc, err := startProcess("node-sidecar", nodeCmd)
	if err != nil {
		stopProcess(apiProc)
		return nil, err
	}
	return &processStack{
		processes: []*procHandle{apiProc, nodeProc},
		baseURL:   nodeProc.url,
	}, nil
}
