package modules

import (
	"encoding/json"
	"fmt"

	"github.com/basalith/basalith/internal/system"
)

// ViewPath is the modules view readable by the console, which does not read
// basalith.conf (secrets).
const ViewPath = "/etc/basalith/modules.json"

// View is what the console and the alerts know about the modules: never a
// secret, only the state, the instructions left to the user and the
// configured alert channels.
type View struct {
	Modules       map[Name]bool   `json:"modules"`
	Expect        map[Name]string `json:"expect"`
	AlertChannels []string        `json:"alertChannels"`
	// UpdatesTime is the slot of the updates module (HH:MM); empty in a
	// view written by a version that does not know it.
	UpdatesTime string `json:"updatesTime,omitempty"`
}

// Set returns the state of the modules of the view; a module that it does not name
// (view written by a version that did not know it) takes its default
// value, like a key missing from basalith.conf.
func (v View) Set() Set {
	s := Defaults()
	for n, on := range v.Modules {
		s[n] = on
	}
	return s
}

// WriteView writes the view, atomically (0644 root:root).
func WriteView(f system.Files, v View) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := f.MkdirAll("/etc/basalith", 0o755, "root", "root"); err != nil {
		return fmt.Errorf("writing %s failed: %w", ViewPath, err)
	}
	if err := f.Write(ViewPath, append(data, '\n'), 0o644, "root", "root"); err != nil {
		return fmt.Errorf("writing %s failed: %w", ViewPath, err)
	}
	return nil
}

// ReadView reads the view.
func ReadView(f system.Files) (View, error) {
	data, err := f.Read(ViewPath)
	if err != nil {
		return View{}, fmt.Errorf("reading %s failed: %w", ViewPath, err)
	}
	var v View
	if err := json.Unmarshal(data, &v); err != nil {
		return View{}, fmt.Errorf("%s unreadable: %w", ViewPath, err)
	}
	return v, nil
}
