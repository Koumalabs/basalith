package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/basalith/basalith/internal/install"
)

// Screen 3: the summary (mockup 9, without the "Update" line, which
// will come in plan 4). Like the text mode: without the console, no tunnel, no
// address, no account; without an account, how to create it; with a provided
// certificate, how to reload it at its renewal. An empty field of the
// summary is not displayed.

// labelColumn is the column of the values under "Administrator account".
const labelColumn = 25

func (m Model) viewDone() string {
	st := m.cfg.styles
	sum := m.prog.sum
	dur := durationLabel(sum.Elapsed)
	title := "  " + st.bold.Render(st.ok.Render("✓ Basalith is installed."))
	lines := []string{
		m.header("step 3/3 · done"),
		"",
		padTo(title, m.width-width(dur)) + st.dim.Render(dur),
		"",
	}
	// blank separates two blocks, never doubling the empty line.
	blank := func() {
		if lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
	}
	if sum.ConsoleOff {
		lines = append(lines, m.wrapStyled(install.ConsoleOffLine, "  ", "  ", st.dim)...)
		blank()
	} else {
		if sum.SSHCommand != "" || sum.ConsoleURL != "" {
			lines = append(lines, "  "+st.bold.Render("Open the console")+"  from your computer:")
			if sum.SSHCommand != "" {
				lines = append(lines, "     "+sum.SSHCommand)
				if strings.Contains(sum.SSHCommand, install.SSHPlaceholder) {
					lines = append(lines, m.wrapStyled(install.SSHPlaceholderLine, "     ", "     ", st.dim)...)
				}
			}
			if sum.ConsoleURL != "" {
				lines = append(lines, "     then  "+sum.ConsoleURL)
			}
		}
		if sum.TailscaleURL != "" {
			lines = append(lines, "  "+st.dim.Render("Tailscale detected: also at "+sum.TailscaleURL))
		}
		account := ""
		switch {
		case sum.NoAdmin:
			account = install.NoAdminLine(sum.AdminEmail)
		case sum.AdminExisted:
			account = sum.AdminEmail + " · account already exists, password unchanged"
		case sum.AdminEmail != "":
			account = sum.AdminEmail + " · password chosen in step 1"
		}
		// The account and the logs go together, like on the mockup.
		blank()
		if account != "" {
			lines = append(lines, wrap(account, m.width, padTo("  "+st.bold.Render("Administrator account"), labelColumn), strings.Repeat(" ", labelColumn))...)
		}
	}
	logDir := sum.LogDir
	if logDir == "" {
		logDir = install.LogDir
	}
	lines = append(lines, padTo("  "+st.bold.Render("Logs"), labelColumn)+logDir)
	if sum.AutoReboot != "" {
		lines = append(lines, wrap(sum.AutoReboot, m.width, padTo("  "+st.bold.Render("Automatic restart"), labelColumn), strings.Repeat(" ", labelColumn))...)
	}
	if sum.Memory != "" {
		lines = append(lines, m.wrapStyled(sum.Memory, "  ", "  ", lipgloss.NewStyle())...)
	}
	if sum.CertFingerprint != "" {
		lines = append(lines, m.wrapStyled("Certificate: self-signed, fingerprint "+sum.CertFingerprint, "  ", "  ", lipgloss.NewStyle())...)
	}
	if sum.UnprovenAddress != "" {
		lines = append(lines, m.wrapStyled(install.AddressUnprovenLine(sum.UnprovenAddress), "  ", "  ", lipgloss.NewStyle())...)
	}
	if sum.PrivateAddress != "" {
		lines = append(lines, m.wrapStyled(install.AddressPrivateLine(sum.PrivateAddress), "  ", "  ", lipgloss.NewStyle())...)
	}
	if sum.ProvidedCert {
		lines = append(lines, "")
		for _, l := range install.ProvidedCertLines() {
			lines = append(lines, m.wrapStyled(l, "  ", "  ", lipgloss.NewStyle())...)
		}
	}
	if sum.AlertsOff {
		blank()
		lines = append(lines, m.wrapStyled(install.AlertsOffer, "  ", "  ", st.dim)...)
	}
	return strings.Join(lines, "\n")
}
