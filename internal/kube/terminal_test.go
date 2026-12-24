package kube

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const terminalFixture = `{
 "kind":"Config","apiVersion":"v1","current-context":"other",
 "contexts":[
  {"name":"other","context":{"cluster":"example","namespace":"wrong"}},
  {"name":"lab east","context":{"cluster":"example","user":"tester","namespace":"original"}}
 ],
 "clusters":[{"name":"example","cluster":{"server":"https://example.invalid"}}],
 "users":[{"name":"tester","user":{"token":"fake-value"}}]
}`

func TestTerminalConfigScope(t *testing.T) {
	t.Chdir(t.TempDir())
	var data map[string]any
	if err := json.Unmarshal([]byte(terminalFixture), &data); err != nil {
		t.Fatal(err)
	}
	r := NewRunner("orders", "lab east")
	sources := "first file" + string(os.PathListSeparator) + "second"
	t.Setenv("KUBECONFIG", sources)
	config, err := r.writeTerminalConfig(t.TempDir(), data)
	if err != nil {
		t.Fatal(err)
	}
	paths := filepath.SplitList(config)
	if len(paths) != 3 || os.Getenv("KUBECONFIG") != sources {
		t.Fatalf("unexpected config paths %q", config)
	}
	for i, name := range []string{"first file", "second"} {
		absolute, _ := filepath.Abs(name)
		if paths[i+1] != absolute {
			t.Fatalf("wrong path order %q", paths)
		}
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var overlay map[string]any
	if err = json.Unmarshal(raw, &overlay); err != nil {
		t.Fatal(err)
	}
	contexts := sliceValue(overlay["contexts"])
	if overlay["current-context"] != r.Context || len(contexts) != 1 || overlay["users"] != nil || overlay["clusters"] != nil || strings.Contains(string(raw), "fake-value") {
		t.Fatalf("unexpected context overlay %s", raw)
	}
	entry := mapValue(contexts[0])
	scope := mapValue(entry["context"])
	if entry["name"] != r.Context || scope["namespace"] != r.Namespace || scope["cluster"] != "example" || scope["user"] != "tester" {
		t.Fatalf("wrong scope %s", raw)
	}
	r.Context = "missing"
	if _, err := r.writeTerminalConfig(t.TempDir(), data); err == nil {
		t.Fatal("fell back to another context")
	}
}

func TestTerminalConfigWithKubectl(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skip("kubectl unavailable")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("KUBECONFIG", "")
	path := filepath.Join(home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(terminalFixture), 0600); err != nil {
		t.Fatal(err)
	}
	r := NewRunner("orders", "lab east")
	config, err := r.TerminalConfig(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", config)
	name, ns, err := NewRunner("", "").CurrentContext(context.Background())
	if err != nil || name != r.Context || ns != r.Namespace {
		t.Fatalf("merged scope %q/%q: %v", name, ns, err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != terminalFixture {
		t.Fatal("source kubeconfig changed")
	}
}
