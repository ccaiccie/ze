// Design: docs/architecture/fleet-config.md -- end-to-end checks for template validation refusal and secret masking
// Related: misc_fixture_managed_fleet_hold.go -- fleetHoldRunWithHubConfig, fleetHoldImportBeside
// Related: plugin_fixture_support_archive.go -- supportArchivePath, supportArchiveMember
// Related: register_managed_fleet_template.go -- registers managed/fleet-template-refused and managed/fleet-template-mask

package fixture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ze-software/ze/internal/component/config/secret"
	"github.com/ze-software/ze/internal/core/textbuf"
	"github.com/ze-software/ze/internal/test/runner"
)

const (
	fleetTmplDevicePlaceholder   = "{{.DeviceName}}"
	fleetTmplValidSource         = "system {\n    host {{.DeviceName}};\n}"
	fleetTmplBadSecretMarker     = "CLEAR_TEMPLATE_SECRET_MARKER_42" //nolint:gosec // G101 -- test fixture marker
	fleetTmplBadEphemeralMarker  = "CLEAR_EPHEMERAL_MARKER_42"       //nolint:gosec // G101 -- test fixture marker
	fleetTmplMaskSecretPlaintext = "template-secret-marker-99"       //nolint:gosec // G101 -- test fixture secret
	fleetTmplBFDHexSecret        = "deadbeefcafe0123"                //nolint:gosec // G101 -- test fixture key
	fleetTmplUnrelatedSourceLeaf = "\"static\""
)

func fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, extraTop, tmplBody, extraServers string) string {
	var b textbuf.Buffer
	b.Str(extraTop)
	b.Str(restoreClientSSHListener(sshPort))
	b.Str("bus {\n    hub {\n")
	b.Str(tmplBody)
	b.Str("        server local { ip 127.0.0.1; port ").Str(pluginPort).
		Str("; secret \"").Str(caTrustPluginSecret).Str("\"; }\n")
	b.Str("        server central {\n")
	b.Str("            ip 127.0.0.1;\n")
	b.Str("            port ").Str(managedPort).Str(";\n")
	b.Str("            secret \"").Str(caTrustHubSecret).Str("\";\n")
	b.Str("            client ").Str(caTrustClientName).Str(" {\n")
	b.Str("                secret \"").Str(caTrustClientSecret).Str("\";\n")
	b.Str("                group edge;\n")
	b.Str("            }\n")
	b.Str("        }\n")
	b.Str(extraServers)
	b.Str("    }\n}\n")
	return b.String()
}

type templateRefusalCheck struct {
	name      string
	config    string
	wantText  string
	forbidLog string
}

func requireTemplateValidateRefusal(ctx context.Context, env []string, tc templateRefusalCheck) error {
	code, stdout, stderr, err := runCaptured(ctx, env, tc.config, "ze", "config", "validate", "-")
	if err != nil {
		return fmt.Errorf("%s: ze config validate failed to run: %w\n%s%s", tc.name, err, stdout, stderr)
	}
	if code == 0 {
		return fmt.Errorf("%s: ze config validate unexpectedly accepted invalid config:\n%s", tc.name, stdout)
	}
	combined := stdout + "\n" + stderr
	if tc.wantText != "" && !strings.Contains(combined, tc.wantText) {
		return fmt.Errorf("%s: ze config validate refusal missing %q:\n%s", tc.name, tc.wantText, combined)
	}
	if tc.forbidLog != "" && strings.Contains(combined, tc.forbidLog) {
		return fmt.Errorf("%s: ze config validate leaked secret/ephemeral marker %q:\n%s", tc.name, tc.forbidLog, combined)
	}
	return nil
}

// managedFleetTemplateRefusedDriver validates spec-fleet-2 AC-12, AC-16, AC-19,
// AC-22, and AC-25: `ze config validate` and live hub reload refuse malformed
// templates, clear secrets, ephemeral leaves, nested templates, missing template
// refs, and server-block group disagreements while leaving served versions intact.
//
// Args: <hub-ssh-port> <hub-plugin-port> <hub-managed-port>.
func managedFleetTemplateRefusedDriver(ctx context.Context, args []string) error {
	return fleetHoldRunWithHubConfig(ctx, "managed/fleet-template-refused", args, false,
		func(sshPort, pluginPort, managedPort string) string {
			tmplBody := "        template base {\n" +
				"            source " + strconv.Quote(fleetTmplValidSource) + ";\n" +
				"        }\n" +
				"        group edge {\n" +
				"            template base;\n" +
				"        }\n"
			return fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "", tmplBody, "")
		},
		func(ctx context.Context, s *fleetHoldScenario) error {
			sshPort, pluginPort, managedPort := args[0], args[1], args[2]
			managedNum, err := strconv.Atoi(managedPort)
			if err != nil {
				return fmt.Errorf("hub-managed-port %q: %w", managedPort, err)
			}
			extraPorts, _, err := runner.ReservePorts(managedNum+2, 1)
			if err != nil {
				return fmt.Errorf("reserve extra managed port: %w", err)
			}
			defer extraPorts.Release()
			backupPort := strconv.Itoa(extraPorts.Start)

			goodGroup := "        template base {\n            source " + strconv.Quote(fleetTmplValidSource) + ";\n        }\n" +
				"        group edge { template base; }\n"
			disagreeServer := "        server backup {\n" +
				"            ip 127.0.0.1;\n" +
				"            port " + backupPort + ";\n" +
				"            secret \"" + caTrustHubSecret + "\";\n" +
				"            client " + caTrustClientName + " { secret \"" + caTrustClientSecret + "\"; group other; }\n" +
				"        }\n"

			checks := []templateRefusalCheck{
				{
					name: "unknown-placeholder",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        template bad-ph { source \"system { host {{.Unknown}}; }\"; }\n", ""),
					wantText: "bad-ph",
				},
				{
					name: "placeholder-statement-name",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        template bad-stmt { source \"{{.DeviceName}} { host x; }\"; }\n", ""),
					wantText: "bad-stmt",
				},
				{
					name: "clear-secret-in-template",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        template bad-sec { source "+strconv.Quote(
							"bus { hub { server s { ip 127.0.0.1; port 17901; secret \""+fleetTmplBadSecretMarker+"\"; } } }",
						)+"; }\n", ""),
					wantText:  "ze secret encode",
					forbidLog: fleetTmplBadSecretMarker,
				},
				{
					name: "ephemeral-leaf-in-template",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        template bad-eph { source "+strconv.Quote(
							"system { authentication { user u { plaintext-password \""+fleetTmplBadEphemeralMarker+"\"; } } }",
						)+"; }\n", ""),
					forbidLog: fleetTmplBadEphemeralMarker,
				},
				{
					name: "nested-template",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        template bad-nest { source "+strconv.Quote(
							"bus { hub { template inner { source \"system { host a; }\"; } } }",
						)+"; }\n", ""),
					wantText: "bad-nest",
				},
				{
					name: "missing-template-ref",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						"        group edge { template no-such-template; }\n", ""),
					wantText: "no-such-template",
				},
				{
					name: "group-disagreement",
					config: fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
						goodGroup+"        group other { template base; }\n", disagreeServer),
					wantText: caTrustClientName,
				},
			}
			for _, tc := range checks {
				if err := requireTemplateValidateRefusal(ctx, s.hubImporter, tc); err != nil {
					return err
				}
			}

			return s.withDevice(ctx, func(daemon *cachedBootDaemon) error {
				if err := s.requireFollows(ctx, daemon, restoreClientServedRouterID, "before refused reloads"); err != nil {
					return err
				}

				badTmplCfg := fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
					"        template base { source \"system { host {{.Unknown}}; }\"; }\n        group edge { template base; }\n", "")
				if err := fleetHoldImportBeside(ctx, s.hubImporter, s.hub, caTrustHubName+".conf", []byte(badTmplCfg)); err == nil {
					return errors.New("live hub reload unexpectedly accepted malformed template placeholder")
				}

				disagreeCfg := fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, "",
					goodGroup+"        group other { template base; }\n", disagreeServer)
				if err := fleetHoldImportBeside(ctx, s.hubImporter, s.hub, caTrustHubName+".conf", []byte(disagreeCfg)); err == nil {
					return errors.New("live hub reload unexpectedly accepted server-block group disagreement")
				}

				running, err := storageLiveRequest(ctx, s.hubOperator, "show config running | json")
				if err != nil {
					return fmt.Errorf("show config running | json after refused reloads: %w", err)
				}
				if !strings.Contains(running, fleetTmplDevicePlaceholder) {
					return fmt.Errorf("running hub config lost base template after refused reloads:\n%s", running)
				}
				if strings.Contains(running, "{{.Unknown}}") {
					return fmt.Errorf("running hub config mutated with unknown placeholder after refused reloads:\n%s", running)
				}
				if strings.Contains(running, "backup") {
					return fmt.Errorf("running hub config mutated with disagreeing server after refused reloads:\n%s", running)
				}

				baseline, err := s.baseline(ctx)
				if err != nil {
					return err
				}
				if want := s.version(restoreClientServedRouterID); baseline != want {
					return fmt.Errorf("device baseline changed across refused reloads: got %s, want %s", baseline, want)
				}
				active, err := caTrustActiveConfig(ctx, s.device)
				if err != nil {
					return err
				}
				if !strings.Contains(active, "router-id "+restoreClientServedRouterID) {
					return fmt.Errorf("device active config lost served router-id %s:\n%s", restoreClientServedRouterID, active)
				}
				return storageLiveOK("validate and commit refused malformed templates and group disagreement while keeping served versions")
			})
		})
}

func requireMaskInvariants(surface, body string, wantPresent, forbid []string) error {
	for _, want := range wantPresent {
		if !strings.Contains(body, want) {
			return fmt.Errorf("%s missing expected text %q:\n%s", surface, want, body)
		}
	}
	for _, bad := range forbid {
		if strings.Contains(body, bad) {
			return fmt.Errorf("%s leaked secret text %q:\n%s", surface, bad, body)
		}
	}
	return nil
}

// managedFleetTemplateMaskDriver validates spec-fleet-2 AC-20 and AC-23: dump
// (Encoded and Strip), show config running, and the support bundle mask
// template secrets and unlisted ze:sensitive leaves while keeping template text
// and unrelated source leaves readable.
//
// Args: <hub-ssh-port> <hub-plugin-port> <hub-managed-port>.
func managedFleetTemplateMaskDriver(ctx context.Context, args []string) error {
	encodedSecret, err := secret.Encode(fleetTmplMaskSecretPlaintext)
	if err != nil {
		return fmt.Errorf("encode fixture template secret: %w", err)
	}
	var hubCfgText string
	return fleetHoldRunWithHubConfig(ctx, "managed/fleet-template-mask", args, false,
		func(sshPort, pluginPort, managedPort string) string {
			extraTop := "bfd {\n" +
				"    profile mask-test {\n" +
				"        auth {\n" +
				"            type keyed-sha1;\n" +
				"            key-id 1;\n" +
				"            secret-hex \"" + fleetTmplBFDHexSecret + "\";\n" +
				"        }\n" +
				"    }\n" +
				"}\n" +
				"bgp {\n" +
				"    router-id 1.1.1.1;\n" +
				"    session { asn { local 65000; } }\n" +
				"}\n" +
				"static {\n" +
				"    table default {\n" +
				"        route 10.99.0.0/24 { blackhole { } }\n" +
				"    }\n" +
				"}\n" +
				"redistribute {\n" +
				"    destination bgp {\n" +
				"        import static { final accept; }\n" +
				"    }\n" +
				"}\n"
			tmplSrc := "system { host {{.DeviceName}}; }\nbus { hub { server peer { ip 127.0.0.1; port 17901; secret \"" + encodedSecret + "\"; } } }"
			tmplBody := "        template edge-sec {\n" +
				"            source " + strconv.Quote(tmplSrc) + ";\n" +
				"        }\n" +
				"        group edge {\n" +
				"            template edge-sec;\n" +
				"        }\n"
			hubCfgText = fleetTmplBuildHubConfig(sshPort, pluginPort, managedPort, extraTop, tmplBody, "")
			return hubCfgText
		},
		func(ctx context.Context, s *fleetHoldScenario) error {
			dumpPath := filepath.Join(s.hub.dir, "dump-input.conf")
			if err := os.WriteFile(dumpPath, []byte(hubCfgText), 0o600); err != nil {
				return fmt.Errorf("write dump config: %w", err)
			}

			dumpOut, dumpErr, code, err := rawCommandStreams(ctx, s.hub.dir, s.hub.env,
				"ze", "show", "config", "dump", dumpPath, "|", renderJSON)
			if err != nil {
				return fmt.Errorf("run show config dump: %w", err)
			}
			if code != 0 {
				return fmt.Errorf("show config dump exited %d: %s%s", code, dumpOut, dumpErr)
			}
			if err := requireMaskInvariants("show config dump", dumpOut,
				[]string{encodedSecret, fleetTmplDevicePlaceholder, fleetTmplUnrelatedSourceLeaf},
				[]string{fleetTmplMaskSecretPlaintext}); err != nil {
				return err
			}

			stripOut, stripErr, code, err := rawCommandStreams(ctx, s.hub.dir, s.hub.env,
				"ze", "show", "config", "dump", "--strip-private", dumpPath, "|", renderJSON)
			if err != nil {
				return fmt.Errorf("run show config dump --strip-private: %w", err)
			}
			if code != 0 {
				return fmt.Errorf("show config dump --strip-private exited %d: %s%s", code, stripOut, stripErr)
			}
			if err := requireMaskInvariants("show config dump --strip-private", stripOut,
				[]string{archiveFixtureMaskText, fleetTmplDevicePlaceholder, fleetTmplUnrelatedSourceLeaf},
				[]string{encodedSecret, fleetTmplMaskSecretPlaintext}); err != nil {
				return err
			}

			running, err := storageLiveRequest(ctx, s.hubOperator, "show config running | json")
			if err != nil {
				return fmt.Errorf("show config running | json: %w", err)
			}
			if err := requireMaskInvariants("show config running | json", running,
				[]string{archiveFixtureMaskText, fleetTmplDevicePlaceholder, fleetTmplUnrelatedSourceLeaf},
				[]string{encodedSecret, fleetTmplMaskSecretPlaintext, fleetTmplBFDHexSecret}); err != nil {
				return err
			}

			archiveDir := filepath.Join(s.hub.dir, "support-out")
			if err := os.MkdirAll(archiveDir, 0o700); err != nil {
				return err
			}
			supOut, supErr, code, err := rawCommandStreams(ctx, s.hub.dir, s.hub.env,
				"ze", "request", "support", "archive", "--module", "config", "--output", archiveDir, "|", renderJSON)
			if err != nil {
				return fmt.Errorf("run ze request support archive: %w", err)
			}
			if code != 0 {
				return fmt.Errorf("ze request support archive exited %d: %s%s", code, supOut, supErr)
			}
			archivePath, err := supportArchivePath(archiveDir)
			if err != nil {
				return err
			}
			cfgJSON, err := supportArchiveMember(archivePath, "config.json")
			if err != nil {
				return err
			}
			if err := requireMaskInvariants("support archive config.json", string(cfgJSON),
				[]string{archiveFixtureMaskText, fleetTmplDevicePlaceholder, fleetTmplUnrelatedSourceLeaf},
				[]string{encodedSecret, fleetTmplMaskSecretPlaintext, fleetTmplBFDHexSecret}); err != nil {
				return err
			}

			return storageLiveOK("dump, running config and support bundle masked template secrets while keeping template text and unrelated source")
		})
}
