package hub

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// ParseRef parses "name@version" or "name" into (name, version). Version 0 means latest.
func ParseRef(ref string) (name string, version int, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", 0, nil
	}
	if n, vStr, ok := strings.Cut(ref, "@"); ok {
		v, err := strconv.Atoi(strings.TrimSpace(vStr))
		if err != nil || v < 1 {
			return "", 0, fmt.Errorf("hub: invalid version reference %q", ref)
		}
		return strings.TrimSpace(n), v, nil
	}
	return ref, 0, nil
}

// GetVersion returns a specific immutable signed version of a member manifest.
func (h *Hub) GetVersion(key string, version int) (Manifest, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.history[key] {
		if m.Version == version {
			return m, true
		}
	}
	return Manifest{}, false
}

// PinParent resolves child.From against the Hub and pins it to an explicit
// "parent@version" so future upgrades to the parent never silently grant new
// powers to child. It also returns the full merged Manifest preview so the
// owner can inspect the exact effective result before approving.
func (h *Hub) PinParent(child Manifest) (pinned Manifest, preview Manifest, err error) {
	if strings.TrimSpace(child.From) == "" {
		return child, child, nil
	}
	parentName, ver, err := ParseRef(child.From)
	if err != nil {
		return Manifest{}, Manifest{}, err
	}
	parentKey := string(KindAgent) + ":" + strings.ToLower(parentName)
	var parent Manifest
	var ok bool
	if ver > 0 {
		parent, ok = h.GetVersion(parentKey, ver)
	} else {
		parent, ok = h.Get(parentKey)
	}
	if !ok {
		return Manifest{}, Manifest{}, fmt.Errorf("%w: parent %q", ErrMemberNotFound, child.From)
	}
	pinned = child
	pinned.From = fmt.Sprintf("%s@%d", parent.Name, parent.Version)
	preview = mergeAgentManifest(parent, pinned)
	return pinned, preview, nil
}

// ResolveEffective returns the complete effective Manifest for a signed child
// agent by merging its pinned parent version with its overrides.
func (h *Hub) ResolveEffective(child Manifest) (Manifest, error) {
	if strings.TrimSpace(child.From) == "" {
		return child, nil
	}
	parentName, ver, err := ParseRef(child.From)
	if err != nil {
		return Manifest{}, err
	}
	if ver == 0 {
		return Manifest{}, fmt.Errorf("hub: signed child %q has unpinned parent %q", child.Name, child.From)
	}
	parentKey := string(KindAgent) + ":" + strings.ToLower(parentName)
	parent, ok := h.GetVersion(parentKey, ver)
	if !ok {
		return Manifest{}, fmt.Errorf("%w: pinned parent %s", ErrMemberNotFound, child.From)
	}
	return mergeAgentManifest(parent, child), nil
}

func mergeAgentManifest(parent, child Manifest) Manifest {
	out := child
	// Inherit parent capabilities + child additions without duplicates.
	seen := map[string]bool{}
	var mergedCan []string
	for _, c := range append(slices.Clone(parent.Can), child.Can...) {
		lc := strings.ToLower(c)
		if !seen[lc] {
			seen[lc] = true
			mergedCan = append(mergedCan, c)
		}
	}
	out.Can = mergedCan

	// Inherit parent rules, overlaid by child rules.
	rules := map[string]string{}
	maps.Copy(rules, parent.Rules)
	maps.Copy(rules, child.Rules)
	out.Rules = rules

	if strings.TrimSpace(out.Body) == "" {
		out.Body = parent.Body
	}
	return out
}
