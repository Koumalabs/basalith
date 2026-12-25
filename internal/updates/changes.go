package updates

import "github.com/basalith/basalith/internal/release"

// Kinds of Change. Only the image is compared: "none" does not say that the
// component will not restart (its settings may change), only that it runs the
// same program.
const (
	ChangeNew     = "new"     // another version
	ChangeRebuilt = "rebuilt" // same version, another image
	ChangeNone    = "none"    // same image
	ChangeUnknown = "unknown" // the latest version does not say
)

// Change is what the latest version of Basalith does to a component. Latest is
// empty when it is unknown.
type Change struct {
	Name      string `json:"name"`
	Installed string `json:"installed"`
	Latest    string `json:"latest,omitempty"`
	Kind      string `json:"kind"`
}

// Changes compares the components of the binary in place to those of the
// latest version, in a fixed order. Valkey only counts with the cache module.
func Changes(installed, latest release.Components, cacheOn bool) []Change {
	names := []string{release.ComponentPostgres, release.ComponentPgBouncer}
	if cacheOn {
		names = append(names, release.ComponentValkey)
	}
	out := make([]Change, 0, len(names))
	for _, n := range names {
		here, there := installed[n], latest[n]
		c := Change{Name: n, Installed: here.Version, Latest: there.Version}
		switch {
		case here.Image == "" || there.Image == "":
			c.Kind = ChangeUnknown
		case here.Image == there.Image:
			c.Kind = ChangeNone
		case here.Version == there.Version:
			c.Kind = ChangeRebuilt
		default:
			c.Kind = ChangeNew
		}
		out = append(out, c)
	}
	return out
}
