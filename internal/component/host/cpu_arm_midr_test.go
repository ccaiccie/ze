package host

import "testing"

func TestDecodeARMModelName(t *testing.T) {
	for _, tc := range []struct {
		name        string
		implementer string
		part        string
		want        string
	}{
		{"arm_neoverse_n1", "0x41", "0xd0c", "ARM Neoverse-N1"},
		{"arm_neoverse_n2", "0x41", "0xd49", "ARM Neoverse-N2"},
		{"arm_neoverse_v2", "0x41", "0xd4f", "ARM Neoverse-V2"},
		{"arm_cortex_a72", "0x41", "0xd08", "ARM Cortex-A72"},
		{"uppercase_hex_with_space", " 0X41 ", " 0XD0C ", "ARM Neoverse-N1"},
		{"ampere_1", "0xc0", "0xac3", "Ampere Ampere-1"},
		{"microsoft_cobalt_100", "0x6d", "0xd49", "Microsoft Cobalt-100"},
		{"known_vendor_unknown_part", "0x41", "0xdead", "ARM (part 0xdead)"},
		{"known_vendor_no_part", "0x41", "", "ARM"},
		{"unknown_implementer_with_part", "0x99", "0x123", "ARM (implementer 0x99, part 0x123)"},
		{"unknown_implementer_no_part", "0x99", "", "ARM (implementer 0x99)"},
		{"empty_inputs", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeARMModelName(tc.implementer, tc.part); got != tc.want {
				t.Errorf("decodeARMModelName(%q, %q) = %q, want %q", tc.implementer, tc.part, got, tc.want)
			}
		})
	}
}
