package discovery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// writeKubeconfigRaw writes an arbitrary kubeconfig YAML verbatim, for tests
// that need precise control over cluster/user sharing across contexts
// (writeKubeconfig in kubeconfig_source_test.go always gives each context
// its own 1:1 cluster and a single shared user — not enough to exercise
// RemoveContext's "don't delete a cluster/user still used elsewhere" logic).
func writeKubeconfigRaw(t *testing.T, path, yaml string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(yaml), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

const twoContextsSharedClusterKubeconfig = `
apiVersion: v1
kind: Config
clusters:
- name: shared-cluster
  cluster: {server: "https://shared.example"}
- name: dead-cluster
  cluster: {server: "https://dead.example"}
users:
- name: shared-user
  user: {token: shared-token}
- name: dead-user
  user: {token: dead-token}
contexts:
- name: keep-me
  context: {cluster: shared-cluster, user: shared-user}
- name: remove-me
  context: {cluster: shared-cluster, user: dead-user}
current-context: remove-me
`

func TestRemoveContext_RemovesContextButKeepsSharedClusterAndDropsUniqueUser(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeKubeconfigRaw(t, path, twoContextsSharedClusterKubeconfig)

	if err := RemoveContext(path, "remove-me"); err != nil {
		t.Fatalf("RemoveContext: %v", err)
	}

	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}

	if _, ok := cfg.Contexts["remove-me"]; ok {
		t.Error("removed context still present")
	}
	if _, ok := cfg.Contexts["keep-me"]; !ok {
		t.Error("unrelated context was removed")
	}
	// shared-cluster is still referenced by keep-me — must survive.
	if _, ok := cfg.Clusters["shared-cluster"]; !ok {
		t.Error("cluster still referenced by another context was incorrectly deleted")
	}
	// dead-user was only referenced by remove-me — must be cleaned up.
	if _, ok := cfg.AuthInfos["dead-user"]; ok {
		t.Error("orphaned user entry was not cleaned up")
	}
	// shared-user is still referenced — must survive.
	if _, ok := cfg.AuthInfos["shared-user"]; !ok {
		t.Error("user still referenced by another context was incorrectly deleted")
	}
	// current-context pointed at the removed context — must be cleared, not
	// left dangling at a context that no longer exists.
	if cfg.CurrentContext != "" {
		t.Errorf("current-context should have been cleared, got %q", cfg.CurrentContext)
	}
}

func TestRemoveContext_LeavesUnrelatedCurrentContextAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeKubeconfigRaw(t, path, strings.Replace(twoContextsSharedClusterKubeconfig, "current-context: remove-me", "current-context: keep-me", 1))

	if err := RemoveContext(path, "remove-me"); err != nil {
		t.Fatalf("RemoveContext: %v", err)
	}
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if cfg.CurrentContext != "keep-me" {
		t.Errorf("current-context should be untouched, got %q", cfg.CurrentContext)
	}
}

func TestRemoveContext_MissingContextReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeKubeconfigRaw(t, path, twoContextsSharedClusterKubeconfig)

	if err := RemoveContext(path, "does-not-exist"); err == nil {
		t.Fatal("expected an error for a non-existent context, got nil")
	}
}

func TestRemoveContext_WritesABackupBeforeMutating(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeKubeconfigRaw(t, path, twoContextsSharedClusterKubeconfig)

	if err := RemoveContext(path, "remove-me"); err != nil {
		t.Fatalf("RemoveContext: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	foundBackup := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "config.bak-") {
			foundBackup = true
			raw, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
			if readErr != nil {
				t.Fatalf("read backup: %v", readErr)
			}
			if !strings.Contains(string(raw), "remove-me") {
				t.Error("backup should contain the pre-removal content, including the removed context")
			}
		}
	}
	if !foundBackup {
		t.Error("expected a config.bak-<timestamp> backup file to be written")
	}
}

func TestRemoveContext_ResultIsStillReadableByEnumerate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	writeKubeconfigRaw(t, path, twoContextsSharedClusterKubeconfig)

	if err := RemoveContext(path, "remove-me"); err != nil {
		t.Fatalf("RemoveContext: %v", err)
	}

	s := NewKubeconfigFileSource([]string{path})
	got, err := s.Enumerate(context.Background())
	if err != nil {
		t.Fatalf("enumerate after removal: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 remaining context, got %d: %+v", len(got), got)
	}
	if got[0].Identity.Name != "keep-me" {
		t.Errorf("want keep-me, got %q", got[0].Identity.Name)
	}
}
