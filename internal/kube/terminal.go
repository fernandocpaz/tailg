package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TerminalConfig puts a context-only file first in the child shell's
// KUBECONFIG. kubectl resolves its cluster and user from the original files,
// so we don't copy credentials or change the caller's current context.
func (r Runner) TerminalConfig(ctx context.Context, dir string) (string, error) {
	if r.Context == "" || r.Namespace == "" {
		return "", fmt.Errorf("select a context and namespace first")
	}
	runner := r
	runner.Namespace = ""
	config, err := runner.JSON(ctx, "config", "view", "--minify")
	if err != nil {
		return "", err
	}
	return r.writeTerminalConfig(dir, config)
}

func (r Runner) writeTerminalConfig(dir string, config map[string]any) (string, error) {
	var selected map[string]any
	for _, raw := range sliceValue(config["contexts"]) {
		entry := mapValue(raw)
		if entry["name"] == r.Context {
			selected = mapValue(entry["context"])
			break
		}
	}
	if stringValue(selected["cluster"]) == "" {
		return "", fmt.Errorf("context %q has no configured cluster", r.Context)
	}
	overlay, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Config", "current-context": r.Context,
		"contexts": []any{map[string]any{
			"name": r.Context,
			"context": map[string]string{
				"cluster":   stringValue(selected["cluster"]),
				"user":      stringValue(selected["user"]),
				"namespace": r.Namespace,
			},
		}},
	})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, overlay, 0600); err != nil {
		return "", err
	}

	// The shell can change directories. Pin relative paths to tailg's cwd.
	sources := filepath.SplitList(os.Getenv("KUBECONFIG"))
	if len(sources) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		sources = []string{filepath.Join(home, ".kube", "config")}
	}
	var paths []string
	for _, source := range append([]string{path}, sources...) {
		if source == "" {
			continue
		}
		absolute, err := filepath.Abs(source)
		if err != nil {
			return "", err
		}
		if strings.ContainsRune(absolute, os.PathListSeparator) {
			return "", fmt.Errorf("kubeconfig path contains a path list separator")
		}
		paths = append(paths, absolute)
	}
	return strings.Join(paths, string(os.PathListSeparator)), nil
}
