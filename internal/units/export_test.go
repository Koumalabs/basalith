package units

import "io/fs"

// LayoutFile: the owner, group and permissions the layout gives the file
// path; ok is false when the layout does not create it.
func LayoutFile(path string) (owner, group string, perm fs.FileMode, ok bool) {
	for _, f := range layoutFiles {
		if f.path == path {
			return f.owner, f.group, f.perm, true
		}
	}
	return "", "", 0, false
}
