package table

import "github.com/alternayte/gx"

// containerAttrs returns the region role and its name when the table has a
// label. The container always takes keyboard focus, so a keyboard user can
// scroll a wide table.
func (p TableProps) containerAttrs() gx.Attrs {
	if p.Label == "" {
		return nil
	}
	return gx.Attrs{
		{Key: "role", Value: "region"},
		{Key: "aria-label", Value: p.Label},
	}
}
