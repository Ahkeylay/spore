package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

type LaunchConfig struct {
	Binary     string   // e.g. "llama-server", "llama-cli", "strata"
	ModelFlag  string   // default "-m"
	MMProjFlag string   // default "--mmproj"
	ModelPath  string   // primary GGUF shard path
	MMProjPath string   // optional vision projector path
	ExtraArgs  []string // passthrough flags after "--" (e.g. -ngl 99 -c 32768)
}

func Run(ctx context.Context, cfg LaunchConfig) error {
	if cfg.Binary == "" {
		cfg.Binary = "llama-server"
	}
	if cfg.ModelFlag == "" {
		cfg.ModelFlag = "-m"
	}
	if cfg.MMProjFlag == "" {
		cfg.MMProjFlag = "--mmproj"
	}

	args := make([]string, 0, len(cfg.ExtraArgs)+4)
	args = append(args, cfg.ModelFlag, cfg.ModelPath)
	if cfg.MMProjPath != "" {
		args = append(args, cfg.MMProjFlag, cfg.MMProjPath)
	}
	args = append(args, cfg.ExtraArgs...)

	fmt.Fprintf(os.Stderr, "[llama-p2p] launching: %s %v\n", cfg.Binary, args)

	cmd := exec.CommandContext(ctx, cfg.Binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}