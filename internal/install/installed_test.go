package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

// dockerAbsentRunner answers that docker does not exist until the step has
// installed docker-ce; everything else goes to the fixture's fake.
type dockerAbsentRunner struct {
	system.Runner
	mu        sync.Mutex
	installed bool
}

func (d *dockerAbsentRunner) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	d.mu.Lock()
	if strings.HasPrefix(line, "apt-get") && strings.Contains(line, " docker-ce ") {
		d.installed = true
	}
	installed := d.installed
	d.mu.Unlock()
	if strings.HasPrefix(line, "docker version") && !installed {
		_, _ = d.Runner.Run(ctx, c) // recorded by the fake
		return system.Result{}, notFound("docker")
	}
	return d.Runner.Run(ctx, c)
}

const dockerKeyColons = "pub:-:4096:1:8D81803C0EBFCD88:1:::-:::scESCA::::::23::0:\nfpr:::::::::9DC858229FC7DD38854AE2D88D81803C0EBFCD88:\n"

// Docker installed by Basalith: its packages, its source and its key are
// recorded in the state, so that uninstall names exactly those.
func TestRun_RecordsDockerInstalledByBasalith(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("apt-get", out(""), nil)
	fx.fake.On("install -m 0755 -d /etc/apt/keyrings", out(""), nil)
	fx.fake.On("curl", out(""), nil)
	fx.fake.On("chmod a+r", out(""), nil)
	fx.fake.On("gpg", out(dockerKeyColons), nil)
	fx.fake.On("dpkg --print-architecture", out("amd64\n"), nil)
	fx.inst.Runner = &dockerAbsentRunner{Runner: fx.fake}

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, &Installed{
		DockerChecked:  true,
		DockerPackages: []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin"},
		DockerSource:   true,
		DockerKey:      true,
		// fail2ban and its companions were already there (fixture).
		PackagesChecked: true,
	}, fx.state().Installed)
}

// Docker was already there: the state says Basalith installed nothing
// (present and empty), unlike a state from an earlier version (nil: unknown).
func TestRun_RecordsDockerAlreadyThere(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Equal(t, Installed{DockerChecked: true, PackagesChecked: true}, *fx.state().Installed)

	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, map[string]any{"dockerChecked": true, "packagesChecked": true}, got["installed"])
}

// An update of a server installed by an earlier version does not pretend to
// know who installed Docker: the record stays unknown.
func TestReconcile_LeavesInstalledUnknown(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Nil(t, fx.state().Installed)
}

// A record made by a first run is kept when step 1 runs again (a run that
// stopped after Docker was installed): Docker is there by then, but it is
// still Basalith's.
func TestRun_KeepsDockerRecordOnRerun(t *testing.T) {
	fx := newFixture(t)
	fx.writeState(map[string]any{
		"version":   1,
		"done":      map[string]any{},
		"installed": map[string]any{"dockerPackages": []string{"docker.io"}},
	})
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Equal(t, []string{"docker.io"}, fx.state().Installed.DockerPackages)
}

// Docker installed by Basalith, then it does not start: the run fails, and
// the rerun (Docker there by then) still knows the packages are Basalith's.
func TestRun_DockerRecordSurvivesStartFailure(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("apt-get", out(""), nil)
	fx.fake.On("install -m 0755 -d /etc/apt/keyrings", out(""), nil)
	fx.fake.On("curl", out(""), nil)
	fx.fake.On("chmod a+r", out(""), nil)
	fx.fake.On("gpg", out(dockerKeyColons), nil)
	fx.fake.On("dpkg --print-architecture", out("amd64\n"), nil)
	fx.fake.On("systemctl enable --now docker", system.Result{}, exitErr(1, "Job failed"))
	fx.inst.Runner = &dockerAbsentRunner{Runner: fx.fake}

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	fx.fake.On("systemctl enable --now docker", out(""), nil)
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Equal(t, []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin"}, fx.state().Installed.DockerPackages)
}

// guardDpkg: the dpkg-query of the fail2ban step (guard.Ensure).
const guardDpkg = "dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n fail2ban python3-systemd nftables"

// fail2ban installed by Basalith: only the packages that were not there
// before are recorded, so that uninstall offers to remove only those.
func TestRun_RecordsGuardPackagesInstalledByBasalith(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("apt-get", out(""), nil)
	fx.fake.On(guardDpkg, out("nftables ii \n"), exitErr(1, "dpkg-query: no packages found matching fail2ban"))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Equal(t, []string{"fail2ban", "python3-systemd"}, fx.state().Installed.Packages)
	assert.True(t, fx.state().Installed.PackagesChecked)
}

// Everything already there on a first install: checked, nothing recorded.
func TestRun_RecordsGuardPackagesAlreadyThere(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Empty(t, fx.state().Installed.Packages)
	assert.True(t, fx.state().Installed.PackagesChecked)
}

// An update of a server installed by an earlier version: a package the
// update installs (the user removed it) is recorded, the others stay unknown.
func TestReconcile_RecordsOnlyWhatItInstalls(t *testing.T) {
	fx := reconcileFixture(t)
	fx.fake.On("apt-get", out(""), nil)
	fx.fake.On(guardDpkg, out("fail2ban ii \npython3-systemd ii \n"), exitErr(1, ""))
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	require.NotNil(t, fx.state().Installed)
	assert.Equal(t, []string{"nftables"}, fx.state().Installed.Packages)
	assert.False(t, fx.state().Installed.PackagesChecked, "fail2ban may come from the earlier version")
}

// dpkg-query cannot tell what was there: Docker is installed all the same,
// but the record stays unknown (never "Basalith installed nothing", never
// "Basalith installed everything").
func TestRun_DockerUnknownWhenDpkgFails(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("apt-get", out(""), nil)
	fx.fake.On("install -m 0755 -d /etc/apt/keyrings", out(""), nil)
	fx.fake.On("curl", out(""), nil)
	fx.fake.On("chmod a+r", out(""), nil)
	fx.fake.On("gpg", out(dockerKeyColons), nil)
	fx.fake.On("dpkg --print-architecture", out("amd64\n"), nil)
	fx.fake.On("dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n docker-ce", system.Result{}, exitErr(2, "dpkg: error: database broken"))
	fx.inst.Runner = &dockerAbsentRunner{Runner: fx.fake}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	in := fx.state().Installed
	require.NotNil(t, in, "the source and key Basalith wrote are recorded")
	assert.False(t, in.DockerChecked)
	assert.Empty(t, in.DockerPackages)
	assert.True(t, in.DockerSource)
}
