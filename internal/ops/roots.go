package ops

import (
	"path/filepath"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
)

// ConnectedRoots returns the roots of the catalogued drives connected now.
func ConnectedRoots(store *catalog.Store) (Roots, error) {
	online, _, err := drives.Connected(store)
	if err != nil {
		return nil, err
	}
	r := Roots{}
	for id, v := range online {
		d, ok := store.Drive(id)
		if !ok {
			continue
		}
		r[id] = filepath.Join(v.MountPoint, filepath.FromSlash(d.ScanRoot))
	}
	return r, nil
}
