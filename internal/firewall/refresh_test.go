package firewall_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

func savedSpec(t *testing.T, root string) firewall.Spec {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	require.NoError(t, err)
	var s firewall.Spec
	require.NoError(t, json.Unmarshal(b, &s))
	return s
}

// sshd moved from 22 to 2222: 2222 is added to the saved spec and loaded,
// without probe nor rollback timer; 22 stays.
func TestRefresh_AddsNewSSHPort(t *testing.T) {
	root := bootRoot(t, `{"ssh_ports":[22],"pooler_port":6432,"extra_ports":[443]}`)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222})
	require.NoError(t, err)
	assert.Equal(t, []int{2222}, added)
	assert.Equal(t, []string{load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 22, 2222 } accept")
	s := savedSpec(t, root)
	assert.Equal(t, []int{22, 2222}, s.SSHPorts)
	assert.Equal(t, []int{443}, s.ExtraPorts)
}

const listTableN = "nft -n list table inet basalith"

// Nothing new and every saved SSH port in the loaded table: no reload,
// nothing written.
func TestRefresh_NothingNew(t *testing.T) {
	const js = `{"ssh_ports":[22,2222],"pooler_port":6432}`
	root := bootRoot(t, js)
	fk := systemtest.New(t).
		On("nft", system.Result{}, nil).
		On(listTableN, system.Result{Stdout: []byte("table inet basalith {\n\tchain input {\n\t\ttcp dport { 22, 2222 } accept\n\t}\n}\n")}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Equal(t, []string{listTableN}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	assert.Equal(t, js, string(b))
}

// firewall.json lists 2222 but the loaded table lacks it (stale or edited
// table): refresh reloads the saved rules, without probe, and removes
// nothing. firewall.json is unchanged.
func TestRefresh_ReloadsWhenSSHPortMissingFromTable(t *testing.T) {
	const js = `{"ssh_ports":[22,2222],"pooler_port":6432}`
	root := bootRoot(t, js)
	fk := systemtest.New(t).
		On("nft", system.Result{}, nil).
		On(listTableN, system.Result{Stdout: []byte("table inet basalith {\n\tchain input {\n\t\ttcp dport 22 accept\n\t}\n}\n")}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{22})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Equal(t, []string{listTableN, load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 22, 2222 } accept")
	b, _ = os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	assert.Equal(t, js, string(b))
}

// The table is not loaded at all (flushed) while firewall.json is there:
// refresh loads it, like boot.
func TestRefresh_LoadsWhenTableAbsent(t *testing.T) {
	const js = `{"ssh_ports":[22],"pooler_port":6432}`
	root := bootRoot(t, js)
	fk := systemtest.New(t).
		On("nft", system.Result{}, nil).
		On(listTableN, system.Result{}, &system.ExitError{Cmd: "nft", Code: 1, Stderr: "Error: No such file or directory"})
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{22})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Equal(t, []string{listTableN, load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 22 } accept")
}

// The reload is refused: the old firewall.nft is put back, the error says so.
func TestRefresh_ReloadFailureKeepsOld(t *testing.T) {
	const js = `{"ssh_ports":[22,2222],"pooler_port":6432}`
	root := bootRoot(t, js)
	fk := systemtest.New(t).
		On("nft -f", system.Result{}, &system.ExitError{Cmd: "nft", Code: 1, Stderr: "syntax error"}).
		On(listTableN, system.Result{Stdout: []byte("tcp dport 22 accept\n")}, nil)
	_, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{22})
	require.Error(t, err)
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Equal(t, "old\n", string(b))
	b, _ = os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	assert.Equal(t, js, string(b))
}

func TestAcceptPorts(t *testing.T) {
	table := "tcp dport { 22, 6432, 8000-8002 } accept\nudp dport { 53, 51820 } accept\nudp dport 41641 accept\ntcp dport ssh accept\n"
	assert.Equal(t, map[int]bool{22: true, 6432: true, 8000: true, 8001: true, 8002: true}, firewall.AcceptPorts(table, "tcp"))
	assert.Equal(t, map[int]bool{53: true, 51820: true, 41641: true}, firewall.AcceptPorts(table, "udp"))
}

// No firewall.json (UFW mode, module disabled): nothing to do.
func TestRefresh_NoSavedSpec(t *testing.T) {
	root := bootRoot(t, "")
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Empty(t, fk.Lines())
}

// A port that is now Postgres or the console is never opened.
func TestRefresh_SkipsClosedPorts(t *testing.T) {
	root := bootRoot(t, `{"ssh_ports":[22],"pooler_port":6432,"postgres_port":5432,"console_port":8080}`)
	fk := systemtest.New(t).
		On("nft", system.Result{}, nil).
		On(listTableN, system.Result{Stdout: []byte("tcp dport 22 accept\n")}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{5432, 8080})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Equal(t, []string{listTableN}, fk.Lines())
}

// A candidate equal to the pooler or the cache port is not an SSH port to
// add (the spec would be refused): it is skipped, and the real new SSH port
// is still added.
func TestRefresh_SkipsPoolerAndCachePorts(t *testing.T) {
	root := bootRoot(t, `{"ssh_ports":[22],"pooler_port":6432,"cache_port":6380}`)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	added, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222, 6380, 6432})
	require.NoError(t, err)
	assert.Equal(t, []int{2222}, added)
	assert.Equal(t, []int{22, 2222}, savedSpec(t, root).SSHPorts)
}

// nft refuses the new rules: the old table stays loaded (nft -f is atomic),
// the old firewall.nft is put back and firewall.json is not changed.
func TestRefresh_LoadFailureKeepsOld(t *testing.T) {
	const js = `{"ssh_ports":[22],"pooler_port":6432}`
	root := bootRoot(t, js)
	fk := systemtest.New(t).On("nft", system.Result{}, &system.ExitError{Cmd: "nft", Code: 1, Stderr: "syntax error"})
	_, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222})
	require.Error(t, err)
	assert.Equal(t, []string{load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Equal(t, "old\n", string(b))
	b, _ = os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	assert.Equal(t, js, string(b))
}

// An unreadable firewall.json is an error: refresh does not guess.
func TestRefresh_BadSpec(t *testing.T) {
	root := bootRoot(t, `{not json`)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	_, err := firewall.Refresh(context.Background(), fk, system.Files{Root: root}, []int{2222})
	require.Error(t, err)
	assert.Empty(t, fk.Lines())
}
