// Design: docs/architecture/fleet-config.md -- functional checks for hub template validation and secret masking
// Related: misc_fixture_managed_fleet_template.go -- managedFleetTemplateRefusedDriver, managedFleetTemplateMaskDriver

package fixture

func init() {
	Register("managed/fleet-template-refused", managedFleetTemplateRefusedDriver)
	Register("managed/fleet-template-mask", managedFleetTemplateMaskDriver)
}
