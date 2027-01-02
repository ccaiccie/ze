// Design: docs/architecture/host/inventory.md -- hardware inventory detection

package host

import (
	"strings"

	"github.com/ze-software/ze/internal/core/textbuf"
)

// armImplementers maps /proc/cpuinfo "CPU implementer" hex IDs (ARMv8 MIDR_EL1
// Implementer field) to human-readable vendor names.
var armImplementers = map[string]string{
	"0x41": "ARM",
	"0x42": "Broadcom",
	"0x43": "Cavium",
	"0x46": "Fujitsu",
	"0x48": "HiSilicon",
	"0x4e": "NVIDIA",
	"0x50": "APM",
	"0x51": "Qualcomm",
	"0x53": "Samsung",
	"0x61": "Apple",
	"0x6d": "Microsoft",
	"0xc0": "Ampere",
}

type armPartID struct {
	implementer string
	part        string
}

// armPartModels maps (implementer, part) MIDR_EL1 pairs from /proc/cpuinfo
// to known SoC/core model names.
var armPartModels = map[armPartID]string{
	{"0x41", "0xd03"}: "Cortex-A53",
	{"0x41", "0xd05"}: "Cortex-A55",
	{"0x41", "0xd07"}: "Cortex-A57",
	{"0x41", "0xd08"}: "Cortex-A72",
	{"0x41", "0xd09"}: "Cortex-A73",
	{"0x41", "0xd0a"}: "Cortex-A75",
	{"0x41", "0xd0b"}: "Cortex-A76",
	{"0x41", "0xd0c"}: "Neoverse-N1",
	{"0x41", "0xd0d"}: "Cortex-A77",
	{"0x41", "0xd40"}: "Neoverse-V1",
	{"0x41", "0xd41"}: "Cortex-A78",
	{"0x41", "0xd44"}: "Cortex-X1",
	{"0x41", "0xd46"}: "Cortex-A510",
	{"0x41", "0xd47"}: "Cortex-A710",
	{"0x41", "0xd48"}: "Cortex-X2",
	{"0x41", "0xd49"}: "Neoverse-N2",
	{"0x41", "0xd4a"}: "Neoverse-E1",
	{"0x41", "0xd4f"}: "Neoverse-V2",
	{"0x43", "0x0a1"}: "ThunderX",
	{"0x43", "0x0af"}: "ThunderX2",
	{"0x61", "0x022"}: "M1 Icestorm",
	{"0x61", "0x023"}: "M1 Firestorm",
	{"0x61", "0x032"}: "M2 Blizzard",
	{"0x61", "0x033"}: "M2 Avalanche",
	{"0x6d", "0xd49"}: "Cobalt-100",
	{"0xc0", "0xac3"}: "Ampere-1",
	{"0xc0", "0xac4"}: "Ampere-1A",
}

// decodeARMModelName turns /proc/cpuinfo "CPU implementer" and "CPU part" hex
// identifiers into a human-readable vendor and model string when Linux omits
// an x86-style "model name" line on ARM64 systems.
func decodeARMModelName(implementer, part string) string {
	imp := strings.ToLower(strings.TrimSpace(implementer))
	prt := strings.ToLower(strings.TrimSpace(part))
	if imp == "" {
		return ""
	}
	var tb textbuf.Buffer
	vendor, knownVendor := armImplementers[imp]
	if !knownVendor {
		if prt == "" {
			return tb.Str("ARM (implementer ").Str(imp).Byte(')').String()
		}
		return tb.Str("ARM (implementer ").Str(imp).Str(", part ").Str(prt).Byte(')').String()
	}
	if prt == "" {
		return vendor
	}
	if model, ok := armPartModels[armPartID{implementer: imp, part: prt}]; ok {
		return tb.Str(vendor).Byte(' ').Str(model).String()
	}
	return tb.Str(vendor).Str(" (part ").Str(prt).Byte(')').String()
}
