package firewall_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/basalith/basalith/internal/firewall"
)

func TestRules_Golden(t *testing.T) {
	got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, Tailscale: true}.Nft()
	require.NoError(t, err)
	want, err := os.ReadFile("testdata/basalith.nft")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func TestRules_NoTailscale(t *testing.T) {
	got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432}.Nft()
	require.NoError(t, err)
	assert.NotContains(t, string(got), "41641")
	assert.NotContains(t, string(got), "udp dport {")
	assert.NotContains(t, string(got), "443")
	assert.NotContains(t, string(got), "5432")
	assert.NotContains(t, string(got), "7400")
}

func TestRules_AllSSHPorts(t *testing.T) {
	got, err := firewall.Spec{SSHPorts: []int{2222, 22, 2222}, PoolerPort: 6432}.Nft()
	require.NoError(t, err)
	assert.Contains(t, string(got), "tcp dport { 22, 2222 } accept")
}

func TestRules_NoSSHPortsRefused(t *testing.T) {
	_, err := firewall.Spec{PoolerPort: 6432}.Nft()
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.NotEmpty(t, fe.Fix)
}

func TestValidate(t *testing.T) {
	cases := map[string]firewall.Spec{
		"ssh 0":            {SSHPorts: []int{0}, PoolerPort: 6432},
		"ssh 65536":        {SSHPorts: []int{65536}, PoolerPort: 6432},
		"pooler 0":         {SSHPorts: []int{22}},
		"pooler 5432":      {SSHPorts: []int{22}, PoolerPort: 5432},
		"pooler 7400":      {SSHPorts: []int{22}, PoolerPort: 7400},
		"pooler 443":       {SSHPorts: []int{22}, PoolerPort: 443},
		"pooler = ssh":     {SSHPorts: []int{22, 6432}, PoolerPort: 6432},
		"pooler too large": {SSHPorts: []int{22}, PoolerPort: 70000},
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			var fe *firewall.Error
			require.ErrorAs(t, s.Validate(), &fe)
			assert.NotEmpty(t, fe.Fix)
			_, err := s.Nft()
			assert.Error(t, err)
		})
	}
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22, 2222}, PoolerPort: 6432}.Validate())
}

func TestUnit(t *testing.T) {
	want := `[Unit]
Description=Basalith firewall
DefaultDependencies=no
After=local-fs.target nftables.service
Before=network-pre.target shutdown.target
Wants=network-pre.target
Conflicts=shutdown.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/bin/basalith firewall boot

[Install]
WantedBy=multi-user.target
`
	assert.Equal(t, want, string(firewall.Unit()))
}

// TestNft_Syntax checks the generated file with "nft -c -f" in debian:13
// (pinned image, nftables installed at startup: it is slow).
func TestNft_Syntax(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker absent")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker unreachable")
	}
	ctx := context.Background()
	for name, s := range map[string]firewall.Spec{
		"without tailscale": {SSHPorts: []int{22, 2222}, PoolerPort: 6432},
		"with tailscale":    {SSHPorts: []int{22}, PoolerPort: 6432, Tailscale: true},
		"with cache":        {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6380, Tailscale: true},
		"with udp":          {SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{8443}, ExtraUDPPorts: []int{53, 51820}},
	} {
		t.Run(name, func(t *testing.T) {
			rules, err := s.Nft()
			require.NoError(t, err)
			ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{
					Image: "debian:13",
					Cmd: []string{"sh", "-c",
						"apt-get update -qq >/dev/null && apt-get install -y -qq nftables >/dev/null && touch /ready && sleep 600"},
					Files: []testcontainers.ContainerFile{{
						Reader: bytes.NewReader(rules), ContainerFilePath: "/tmp/basalith.nft", FileMode: 0o644,
					}},
					HostConfigModifier: func(hc *container.HostConfig) { hc.CapAdd = []string{"NET_ADMIN"} },
					WaitingFor: wait.ForExec([]string{"test", "-f", "/ready"}).
						WithStartupTimeout(5 * time.Minute).WithPollInterval(2 * time.Second),
				},
				Started: true,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

			code, r, err := ctr.Exec(ctx, []string{"nft", "-c", "-f", "/tmp/basalith.nft"}, tcexec.Multiplexed())
			require.NoError(t, err)
			var out bytes.Buffer
			_, _ = out.ReadFrom(r)
			assert.Equal(t, 0, code, strings.TrimSpace(out.String()))
		})
	}
}

func TestSpecValidate_PoolerOnConfiguredPostgresPort(t *testing.T) {
	var fe *firewall.Error
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 5433, PostgresPort: 5433}
	require.ErrorAs(t, s.Validate(), &fe)
	assert.Contains(t, fe.Cause, "5433")
	assert.NotEmpty(t, fe.Fix)

	s = firewall.Spec{SSHPorts: []int{22}, PoolerPort: 7500, ConsolePort: 7500}
	require.ErrorAs(t, s.Validate(), &fe)

	// Moved ports: 5432 and 7400 become free again for the pooler.
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 5432, PostgresPort: 5433}.Validate())
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 7400, ConsolePort: 7500}.Validate())

	// Zero: the usual ports (spec written by a previous version).
	b, err := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "postgres_port")
	assert.NotContains(t, string(b), "console_port")
	b, err = json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, PostgresPort: 5433, ConsolePort: 7500})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"postgres_port":5433`)
	assert.Contains(t, string(b), `"console_port":7500`)
}

func TestNft_ExtraPortsAndNoHTTP(t *testing.T) {
	// Unsorted list, with duplicates and the pooler itself.
	got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432,
		ExtraPorts: []int{8443, 3000, 8443, 6432}, ExtraUDPPorts: []int{51820, 53, 51820}, CloseHTTP: true}.Nft()
	require.NoError(t, err)
	want, err := os.ReadFile("testdata/extra-no-http.nft")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))

	got, err = firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{80, 3000}}.Nft()
	require.NoError(t, err)
	assert.Contains(t, string(got), "tcp dport { 80, 3000, 6432 } accept")
}

func TestSpecValidate_ExtraPortPostgresRefused(t *testing.T) {
	for name, s := range map[string]firewall.Spec{
		"postgres":       {SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{8080, 5432}},
		"postgres moved": {SSHPorts: []int{22}, PoolerPort: 6432, PostgresPort: 5433, ExtraPorts: []int{5433}},
		"console":        {SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{7400}},
		"console moved":  {SSHPorts: []int{22}, PoolerPort: 6432, ConsolePort: 7500, ExtraPorts: []int{7500}},
		"zero":           {SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{0}},
		"too big":        {SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{65536}},
	} {
		t.Run(name, func(t *testing.T) {
			var fe *firewall.Error
			require.ErrorAs(t, s.Validate(), &fe)
			assert.NotEmpty(t, fe.Fix)
			_, err := s.Nft()
			assert.Error(t, err)
		})
	}
	var fe *firewall.Error
	require.ErrorAs(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{5432}}.Validate(), &fe)
	assert.Contains(t, fe.Cause, "5432")
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, PostgresPort: 5433, ExtraPorts: []int{5432, 8080}}.Validate())
}

func TestNft_CachePortLimited(t *testing.T) {
	got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6380}.Nft()
	require.NoError(t, err)
	s := string(got)
	limit4 := "tcp dport 6380 ct state new meter basalith_cache4 { ip saddr timeout 60s limit rate over 30/second burst 60 packets } drop"
	limit6 := "tcp dport 6380 ct state new meter basalith_cache6 { ip6 saddr and ffff:ffff:ffff:ffff:: timeout 60s limit rate over 30/second burst 60 packets } drop"
	accept := "tcp dport { 80, 6380, 6432 } accept"
	require.Contains(t, s, limit4)
	require.Contains(t, s, limit6)
	require.Contains(t, s, accept)
	assert.Less(t, strings.Index(s, limit4), strings.Index(s, accept))
	assert.Less(t, strings.Index(s, limit6), strings.Index(s, accept))
	// The meters apply to every source, VPN and container networks included.
	ifaces := strings.Index(s, `iifname { "wg*"`)
	require.GreaterOrEqual(t, ifaces, 0)
	assert.Less(t, strings.Index(s, limit4), ifaces)
	assert.Less(t, strings.Index(s, limit6), ifaces)
	assert.Equal(t, []int{80, 6380, 6432}, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6380}.OpenPorts())

	got, err = firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432}.Nft()
	require.NoError(t, err)
	assert.NotContains(t, string(got), "basalith_cache")
	assert.NotContains(t, string(got), "6380")
}

func TestValidate_CachePortNotPostgres(t *testing.T) {
	for name, s := range map[string]firewall.Spec{
		"postgres":       {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 5432},
		"postgres moved": {SSHPorts: []int{22}, PoolerPort: 6432, PostgresPort: 5433, CachePort: 5433},
		"console":        {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 7400},
		"console moved":  {SSHPorts: []int{22}, PoolerPort: 6432, ConsolePort: 7500, CachePort: 7500},
		"pooler":         {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6432},
		"ssh":            {SSHPorts: []int{22, 2222}, PoolerPort: 6432, CachePort: 2222},
		"https":          {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 443},
		"too big":        {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 65536},
		"negative":       {SSHPorts: []int{22}, PoolerPort: 6432, CachePort: -1},
	} {
		t.Run(name, func(t *testing.T) {
			var fe *firewall.Error
			require.ErrorAs(t, s.Validate(), &fe)
			assert.NotEmpty(t, fe.Fix)
			_, err := s.Nft()
			assert.Error(t, err)
		})
	}
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6380}.Validate())
	// Moved: 5432 is free again.
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, PostgresPort: 5433, CachePort: 5432}.Validate())
}

// Traffic from VPN and container interfaces is accepted whatever the
// Tailscale setting: a service listening on a private or Docker address
// stays reachable from there. Tailscale only adds its UDP port.
func TestNft_InternalInterfaces(t *testing.T) {
	const ifaces = `iifname { "wg*", "tailscale0", "docker0", "br-*" } accept`
	for _, ts := range []bool{false, true} {
		got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, Tailscale: ts}.Nft()
		require.NoError(t, err)
		s := string(got)
		require.Contains(t, s, ifaces)
		assert.Less(t, strings.Index(s, "tcp dport { 22 } accept"), strings.Index(s, ifaces))
		assert.NotContains(t, s, `iifname "tailscale0" accept`)
		assert.Equal(t, ts, strings.Contains(s, "udp dport 41641 accept"))
	}
}

func TestNft_UDPPorts(t *testing.T) {
	got, err := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{51820}}.Nft()
	require.NoError(t, err)
	assert.Contains(t, string(got), "udp dport { 51820 } accept")
	assert.Contains(t, string(got), "tcp dport { 80, 6432 } accept", "a UDP port opens nothing in TCP")
	assert.NotContains(t, string(got), "41641")
}

// Basalith listens only in TCP: no UDP port is reserved, only the range is checked.
func TestSpecValidate_UDPPorts(t *testing.T) {
	assert.NoError(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432,
		ExtraUDPPorts: []int{5432, 7400, 6432, 22, 443}}.Validate())
	for _, p := range []int{0, 65536, -1} {
		var fe *firewall.Error
		require.ErrorAs(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{p}}.Validate(), &fe)
		assert.NotEmpty(t, fe.Fix)
	}
	b, err := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "extra_udp_ports")
	b, err = json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{51820}})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"extra_udp_ports":[51820]`)
}

// The path unit starts the refresh as soon as the sshd configuration or a
// drop-in of ssh.socket changes: before sshd restarts on a new port.
func TestSSHPathUnit(t *testing.T) {
	want := `[Unit]
Description=Basalith firewall: watch the SSH configuration

[Path]
PathChanged=/etc/ssh/sshd_config
PathChanged=/etc/ssh/sshd_config.d
PathChanged=/etc/systemd/system/ssh.socket.d
PathChanged=/run/systemd/generator/ssh.socket.d
Unit=basalith-firewall-ssh.service

[Install]
WantedBy=paths.target
`
	assert.Equal(t, "basalith-firewall-ssh.path", firewall.SSHPathName)
	assert.Equal(t, want, string(firewall.SSHPathUnit()))
}

func TestSSHServiceUnit(t *testing.T) {
	want := `[Unit]
Description=Basalith firewall: add a new SSH port

[Service]
Type=oneshot
TimeoutStartSec=infinity
ExecStart=/usr/local/bin/basalith firewall refresh
NoNewPrivileges=yes
PrivateTmp=yes
`
	assert.Equal(t, "basalith-firewall-ssh.service", firewall.SSHServiceName)
	assert.Equal(t, want, string(firewall.SSHServiceUnit()))
}

// The nftables unit: "systemctl restart nftables" restarts it (PartOf),
// after nftables (After); stop then start stops it then pulls it again
// (PartOf, WantedBy); "systemctl reload nftables" reloads it
// (ReloadPropagatedFrom). Each time it reloads the saved table.
func TestNftablesUnit(t *testing.T) {
	want := `[Unit]
Description=Basalith firewall: reload after nftables
After=nftables.service
PartOf=nftables.service
ReloadPropagatedFrom=nftables.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/bin/basalith firewall boot
ExecReload=/usr/local/bin/basalith firewall boot
NoNewPrivileges=yes
PrivateTmp=yes

[Install]
WantedBy=nftables.service
`
	assert.Equal(t, "basalith-firewall-nftables.service", firewall.NftablesUnitName)
	assert.Equal(t, want, string(firewall.NftablesUnit()))
	// The boot unit is only ordered after nftables (its flush at boot comes
	// first); it does not follow it: once active (RemainAfterExit), it would
	// not run again on "systemctl start nftables".
	assert.NotContains(t, string(firewall.Unit()), "PartOf")
	assert.NotContains(t, string(firewall.Unit()), "WantedBy=nftables")
}

func TestUnitNames(t *testing.T) {
	assert.Equal(t, []string{"basalith-firewall.service", "basalith-firewall-nftables.service",
		"basalith-firewall-ssh.path", "basalith-firewall-ssh.service"}, firewall.UnitNames())
}

// TestUnits_SystemdVerify checks the four units with "systemd-analyze
// verify" in debian:13, enabled next to the nftables.service of the
// distribution: no error, and no ordering cycle in the boot transaction
// (systemd-analyze exits 0 even when it breaks a cycle, so its output is
// read too).
func TestUnits_SystemdVerify(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker absent")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker unreachable")
	}
	ctx := context.Background()
	dir := "/etc/systemd/system/"
	var files []testcontainers.ContainerFile
	for name, data := range map[string][]byte{
		"basalith-firewall.service": firewall.Unit(),
		firewall.NftablesUnitName:   firewall.NftablesUnit(),
		firewall.SSHPathName:        firewall.SSHPathUnit(),
		firewall.SSHServiceName:     firewall.SSHServiceUnit(),
	} {
		files = append(files, testcontainers.ContainerFile{Reader: bytes.NewReader(data), ContainerFilePath: dir + name, FileMode: 0o644})
	}
	files = append(files, testcontainers.ContainerFile{Reader: strings.NewReader("#!/bin/sh\n"), ContainerFilePath: firewall.BinaryPath, FileMode: 0o755})
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "debian:13",
			Cmd: []string{"sh", "-c",
				"apt-get update -qq >/dev/null && apt-get install -y -qq systemd nftables >/dev/null && touch /ready && sleep 600"},
			Files: files,
			WaitingFor: wait.ForExec([]string{"test", "-f", "/ready"}).
				WithStartupTimeout(5 * time.Minute).WithPollInterval(2 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

	inCtr := func(cmd ...string) (int, string) {
		code, r, err := ctr.Exec(ctx, cmd, tcexec.Multiplexed())
		require.NoError(t, err)
		var out bytes.Buffer
		_, _ = out.ReadFrom(r)
		return code, strings.TrimSpace(out.String())
	}
	code, out := inCtr("systemctl", "enable", "nftables.service", "basalith-firewall.service",
		firewall.NftablesUnitName, firewall.SSHPathName)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "nftables.service.wants/"+firewall.NftablesUnitName)

	code, out = inCtr("sh", "-c", "cd "+dir+" && systemd-analyze verify --man=no basalith-firewall.service "+
		firewall.NftablesUnitName+" "+firewall.SSHPathName+" "+firewall.SSHServiceName+" multi-user.target 2>&1")
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "cycle")
	assert.NotContains(t, out, "basalith")
}
