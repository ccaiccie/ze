// Design: docs/architecture/iface/management.md -- a commit that changes the interface backend
// Related: backend_switch.go -- runtime backend switching and rollback settling
// Related: instance_validate.go -- refuseInstanceBackend

package iface

import (
	"github.com/ze-software/ze/internal/component/config"
	"github.com/ze-software/ze/internal/core/networkinstance"
)

func init() {
	if err := config.RegisterCandidateVerifier("interface-instance-backend-switch", verifyIfaceBackendSwitch); err != nil {
		panic("BUG: iface: backend switch verifier registration failed: " + err.Error())
	}
}

// verifyIfaceBackendSwitch refuses a reload transition that changes the
// interface backend while the candidate declares a named network instance.
func verifyIfaceBackendSwitch(previous, candidate map[string]any) error {
	// refuse-by-default: guards config.RunCandidateVerifiers -- static validation and rollbacks pass previous == nil
	if previous == nil {
		return nil
	}
	// refuse-by-default: guards config.RunCandidateVerifiers -- a nil candidate holds no configuration to check
	if candidate == nil {
		return nil
	}
	// refuse-by-default: guards config.RunCandidateVerifiers -- a previous config without interface had no active backend to switch from
	if _, hadIface := previous[configRootInterface]; !hadIface {
		return nil
	}
	// refuse-by-default: guards config.RunCandidateVerifiers -- a candidate without network has no named instance
	if _, hasNet := candidate[networkinstance.ConfigRoot]; !hasNet {
		return nil
	}
	prevBackend := ifaceBackendFromMap(previous)
	candBackend := ifaceBackendFromMap(candidate)
	if prevBackend == candBackend {
		return nil
	}
	instances, err := networkinstance.ParseMap(candidate)
	if err != nil {
		return err
	}
	return (&ifaceConfig{Backend: candBackend, Instances: instances}).refuseInstanceBackend(&ifaceConfig{Backend: prevBackend})
}

func ifaceBackendFromMap(tree map[string]any) string {
	ifaceMap, ok := tree[configRootInterface].(map[string]any)
	// refuse-by-default: guards verifyIfaceBackendSwitch -- an omitted interface container uses defaultBackendName
	if !ok {
		return defaultBackendName
	}
	if b, ok := ifaceMap["backend"].(string); ok && b != "" {
		return b
	}
	return defaultBackendName
}
