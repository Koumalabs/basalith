package install

import (
	"context"
	"fmt"
	"maps"

	"github.com/basalith/basalith/internal/config"
)

// UpdatesReboot says whether the automatic restart option is on in
// basalith.conf. An unreadable file is an error: nothing is assumed.
func (i *Installer) UpdatesReboot(context.Context) (bool, error) {
	b, err := i.base()
	if err != nil {
		return false, fmt.Errorf("%s", stepMessage(err))
	}
	s, err := parseSettings(withLegacy(b.conf, b.st))
	if err != nil {
		return false, fmt.Errorf("settings unreadable: %w", err)
	}
	return s.UpdatesReboot, nil
}

// SetUpdatesReboot turns the automatic restart option on or off in
// basalith.conf (through Settings.Put: the key is written only when on,
// deleted when off) and updates the settings digest, like ApplyPool. The common
// lock is held by the caller. The nightly "updates apply" reads the file again:
// nothing is restarted.
func (i *Installer) SetUpdatesReboot(_ context.Context, on bool) error {
	b, cur, err := i.moduleBase()
	if err != nil {
		return fmt.Errorf("%s", stepMessage(err))
	}
	next := cur
	next.UpdatesReboot = on
	vals := map[string]string{}
	next.Put(vals)
	conf := maps.Clone(b.conf)
	if v, ok := vals[config.KeyUpdatesReboot]; ok {
		conf[config.KeyUpdatesReboot] = v
	} else {
		delete(conf, config.KeyUpdatesReboot)
	}
	parsed, err := parseSettings(withLegacy(conf, b.st))
	if err != nil {
		return fmt.Errorf("settings unreadable: %w", err)
	}
	data, err := config.FormatFile(conf)
	if err != nil {
		return err
	}
	if err := i.Files.Write(config.DefaultFile, data, 0o640, "root", "basalith"); err != nil {
		return err
	}
	b.st.SettingsDigest = parsed.Digest()
	return b.st.Save()
}
