package install

import (
	"errors"
	"io/fs"
	"sort"
	"strings"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// The tables below are a permanent, read-only copy of the French names that
// Basalith used before the move to English. Nothing converts them any more:
// install and "upgrade apply" refuse a server that still carries one.

// frenchFiles: the old server files. The old console request folders under
// /run/basalith are not listed: /run is a tmpfs, they hold no state to
// convert and vanish at reboot.
var frenchFiles = []string{
	"/etc/basalith/alertes.conf",
	"/var/lib/basalith/alertes-etat.json",
	"/var/lib/basalith/alertes-etat.lock",
	"/var/lib/basalith/alertes-resultat.json",
	"/var/lib/basalith/pool-resultat.json",
	"/var/lib/basalith/inventaire.json",
	"/var/lib/basalith/mises-a-jour.json",
	"/var/lib/basalith/mises-a-jour-tentatives.json",
	"/var/lib/basalith/mises-a-jour-tentatives.json.corrompu",
	"/var/lib/basalith/maj-annonce",
}

// frenchKeys: the old basalith.conf keys.
var frenchKeys = []string{
	"BASALITH_MAJ_HEURE",
	"BASALITH_MAJ_RESEAU",
	"BASALITH_POOL_TAILLE",
	"BASALITH_PG_MAX_CONNEXIONS",
	"BASALITH_MODULE_CERTIFICAT",
	"BASALITH_MODULE_PARE_FEU",
	"BASALITH_MODULE_SAUVEGARDES",
	"BASALITH_MODULE_ALERTES",
	"BASALITH_MODULE_MISES_A_JOUR",
	"BASALITH_ALERTES_API_URL",
	"BASALITH_INVENTAIRE_PATH",
}

// frenchUnits: the old systemd unit names.
var frenchUnits = []string{
	"basalith-alertes.service",
	"basalith-alertes.timer",
	"basalith-inventaire.service",
	"basalith-inventaire.timer",
	"basalith-maj-verif.service",
	"basalith-maj-verif.timer",
	"basalith-maj-auto.service",
	"basalith-maj-auto.timer",
	"basalith-alertes-demande.path",
	"basalith-alertes-demande.service",
	"basalith-pool-demande.path",
	"basalith-pool-demande.service",
}

// FrenchLeftovers returns the sorted French names still on the server: old
// file paths, old unit names (unitExists says whether a unit is
// there) and old keys of conf, the raw keys of basalith.conf as written.
func FrenchLeftovers(f system.Files, unitExists func(name string) bool, conf map[string]string) []string {
	var found []string
	for _, p := range frenchFiles {
		if _, err := f.Lstat(p); err == nil {
			found = append(found, p)
		}
	}
	for _, u := range frenchUnits {
		if unitExists != nil && unitExists(u) {
			found = append(found, u)
		}
	}
	for _, k := range frenchKeys {
		if _, ok := conf[k]; ok {
			found = append(found, k)
		}
	}
	sort.Strings(found)
	return found
}

// HostFrenchLeftovers is FrenchLeftovers on the host f: the units are the
// files of units.UnitDir, the keys those of basalith.conf as it is on disk.
// When basalith.conf is missing and Postgres data exist (the only case where
// install reads it, see restoreKept), the keys are those of the copy kept by
// "uninstall --keep-data" (ConfKeptPath) instead; otherwise that copy is
// never read, so it does not block. An unreadable file has no keys; a
// malformed line does not hide the others.
func HostFrenchLeftovers(f system.Files) []string {
	conf := map[string]string{}
	raw, err := f.Read(config.DefaultFile)
	if errors.Is(err, fs.ErrNotExist) && postgresDataExists(f) {
		raw, err = f.Read(ConfKeptPath)
	}
	if err == nil {
		conf = rawKeys(raw)
	}
	unitExists := func(name string) bool {
		_, err := f.Lstat(units.UnitDir + "/" + name)
		return err == nil
	}
	return FrenchLeftovers(f, unitExists, conf)
}

// FrenchLeftoversMessage is the refusal printed when found is not empty.
func FrenchLeftoversMessage(found []string) string {
	return "This server still uses the French names of an older Basalith. " +
		"Install the step-3 release first (see CHANGELOG.md), then this one. " +
		"Found: " + strings.Join(found, ", ") + "."
}

// rawKeys returns the key names of a basalith.conf as written, without
// validating it: blank lines and lines starting with # or ; are skipped, the
// key is the trimmed text before the first "=". A malformed line is ignored,
// so it cannot hide a French key.
func rawKeys(raw []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if key, _, ok := strings.Cut(line, "="); ok {
			if key = strings.TrimSpace(key); key != "" {
				out[key] = ""
			}
		}
	}
	return out
}
