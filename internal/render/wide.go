package render

import "github.com/Danielrp551/ruki-station/internal/decl"

// Wide is a setting or a rule the layers give that widens what a profile may
// do (Widens), by its kind; or, a Guard, one whose going would, which is the
// same whatever its value, and one in conflict is there still.
type Wide struct {
	Pointer, Value, Kind string
	Guard                bool
}

// guards tells whether a setting is there to narrow what a profile may do: a
// rule that forbids or asks, or a switch that takes a mode away. One that
// widens by being there, as a variable does, is none though its going may too.
func guards(ptr, value string) bool {
	if !Widens(ptr, value, "") {
		return false
	}
	if _, _, rule := listOf(ptr); rule {
		return true
	}
	parts, err := decl.Tokens(ptr)
	return err == nil && len(parts) == 2 && (parts[0] == "permissions" || parts[0] == "autoMode") && !emptyLists[ptr]
}

// WideOf are those the layers give now.
func WideOf(layers Sources, home Home) ([]Wide, error) {
	says, undecided, err := Says(layers, home)
	if err != nil {
		return nil, err
	}
	var out []Wide
	for _, ptr := range keys(says) {
		_, _, rule := listOf(ptr)
		guard := guards(ptr, says[ptr])
		if guard {
			out = append(out, Wide{Pointer: ptr, Guard: true})
		}
		if (rule || !guard) && Widens(ptr, "", says[ptr]) {
			out = append(out, Wide{Pointer: ptr, Value: says[ptr], Kind: wideKind(ptr)})
		}
	}
	for ptr := range undecided {
		if guards(ptr, `"disable"`) {
			out = append(out, Wide{Pointer: ptr, Guard: true})
		}
	}
	return out, nil
}

// wideKind is a setting's kind, as it is counted.
func wideKind(ptr string) string {
	set, _, rule := listOf(ptr)
	switch {
	case rule && set == "/permissions/allow":
		return "allow rules"
	case rule:
		return "rules of " + top(ptr)
	case isHooks(ptr):
		return "events with hooks"
	case top(ptr) == "env":
		return "variables"
	case top(ptr) == pluginsMember:
		return "plugins"
	case marketOf(ptr) != "":
		return "marketplaces"
	}
	return "settings"
}
