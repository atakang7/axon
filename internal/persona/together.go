package persona

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type shared struct {
	UserName string                    `json:"user_name,omitempty"`
	Sections map[string][]DossierEntry `json:"sections"`
	Removed  map[string]time.Time      `json:"removed,omitempty"`
}

// Take is what this machine knows about the user, for their other ones.
func (d *UserDossier) Take() (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	return json.Marshal(shared{d.UserName, d.Sections, d.Removed})
}

// Merge takes in what another machine knows: for each fact, the newest word.
func (d *UserDossier) Merge(_ string, theirs json.RawMessage) error {
	var o shared
	if err := json.Unmarshal(theirs, &o); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	changed := false
	if d.UserName == "" && o.UserName != "" {
		d.UserName, changed = o.UserName, true
	}
	if d.Removed == nil {
		d.Removed = map[string]time.Time{}
	}
	for k, at := range o.Removed {
		if at.After(d.Removed[k]) {
			d.Removed[k], changed = at, true
		}
	}
	cats := make([]string, 0, len(o.Sections))
	for cat := range o.Sections {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	for _, raw := range cats {
		cat := normalizeCategory(raw)
	next:
		for _, e := range o.Sections[raw] {
			for i, mine := range d.Sections[cat] {
				if strings.EqualFold(mine.Key, e.Key) {
					if e.UpdatedAt.After(mine.UpdatedAt) || (e.UpdatedAt.Equal(mine.UpdatedAt) && e.Value > mine.Value) {
						d.Sections[cat][i], changed = e, true
					}
					continue next
				}
			}
			if e.Key != "" && e.UpdatedAt.After(d.Removed[cat+"/"+strings.ToLower(e.Key)]) {
				d.Sections[cat], changed = append(d.Sections[cat], e), true
			}
		}
	}
	for cat, list := range d.Sections {
		var stay []DossierEntry
		for _, e := range list {
			if gone, ok := d.Removed[cat+"/"+strings.ToLower(e.Key)]; !ok || e.UpdatedAt.After(gone) {
				stay = append(stay, e)
			}
		}
		if len(stay) != len(list) {
			d.Sections[cat], changed = stay, true
		}
	}
	if changed {
		d.saveLocked()
	}
	return nil
}
