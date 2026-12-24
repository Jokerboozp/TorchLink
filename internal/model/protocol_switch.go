package model

import (
	"bytes"
	"encoding/json"
	"sort"
)

// ErrBindingChanged reports that a template's protocol binding changed after it was read.
var ErrBindingChanged error = Conflict("产品协议绑定已被其他操作修改，请刷新后重试")

// ProtocolSwitch changes the protocol version that parses a template's data. The
// binding is the single source of that version; the template's protocol
// reference and its compatibility package are written with it atomically.
type ProtocolSwitch struct {
	Create          bool
	ExpectedProduct *Product
	Product         Product
	Package         ProtocolPackage
	Binding         ProductProtocolBinding
	// Expected is the binding read before the switch; nil means there was none.
	Expected *ProductProtocolBinding
	// RequireUnused prevents a direct initial bind from racing with enrollment.
	RequireUnused bool
}

// SameTemplateSnapshot checks configuration, never transient listener health.
func SameTemplateSnapshot(current, expected Product, profiles, expectedProfiles []DeviceAccessProfile) bool {
	current.PreparationStatus = ""
	current.Reusable = false
	expected.PreparationStatus = ""
	expected.Reusable = false
	a, _ := json.Marshal(current)
	b, _ := json.Marshal(expected)
	if !bytes.Equal(a, b) {
		return false
	}
	normalize := func(input []DeviceAccessProfile) []DeviceAccessProfile {
		output := make([]DeviceAccessProfile, 0, len(input))
		for _, p := range input {
			if p.DeviceID == "" {
				p.RuntimeStatus = ""
				p.LastError = ""
				p.LastSuccessAt = 0
				p.LastErrorAt = 0
				output = append(output, p)
			}
		}
		sort.Slice(output, func(i, j int) bool { return output[i].ID < output[j].ID })
		return output
	}
	a, _ = json.Marshal(normalize(profiles))
	b, _ = json.Marshal(normalize(expectedProfiles))
	return bytes.Equal(a, b)
}
