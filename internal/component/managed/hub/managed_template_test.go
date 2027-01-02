// Design: docs/architecture/fleet-config.md -- hub template catalog, resolver, and no-config fetch
// Related: managed_template.go -- TemplateCatalogue, TemplateResolver, TemplateProblem

package hub

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/config"
	"github.com/ze-software/ze/internal/component/config/secret"
	"github.com/ze-software/ze/internal/component/config/storage"
	_ "github.com/ze-software/ze/internal/component/config/system/yang"
	plugin "github.com/ze-software/ze/internal/component/plugin"
	_ "github.com/ze-software/ze/internal/component/plugin/yang"
	"github.com/ze-software/ze/internal/core/metrics"
	"github.com/ze-software/ze/pkg/fleet"
)

const tmplTestSecret = "template-test-client-secret-0123456789" // #nosec G101 -- test fixture secret

func tmplTestSchema(t *testing.T) *config.Schema {
	t.Helper()
	schema, err := config.YANGSchema()
	require.NoError(t, err)
	return schema
}

// VALIDATES: spec-fleet-2 AC-2 -- {{.DeviceName}} and {{.Group}} render into
// valid configuration bytes via TemplateResolver.
func TestTemplateRender(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)

	hubCfg := &plugin.HubConfig{
		Templates: []plugin.HubTemplateConfig{{
			Name:   "edge-default",
			Source: "system {\n    host {{.DeviceName}};\n    domain \"{{.Group}}.example.net\";\n}\n",
		}},
		Groups: []plugin.HubGroupConfig{{
			Name:     "region-west",
			Template: "edge-default",
		}},
		Servers: []plugin.HubServerConfig{{
			Name:         "central",
			Host:         "127.0.0.1",
			Port:         7791,
			Clients:      map[string]string{"edge-01": tmplTestSecret},
			ClientGroups: map[string]string{"edge-01": "region-west"},
		}},
	}

	cat := NewTemplateCatalogue(nil, hubCfg, schema)
	res := NewTemplateResolver(cat, func(string) ([]byte, error) { return nil, fs.ErrNotExist })

	resolved, err := res.Resolve("edge-01")
	require.NoError(t, err)
	require.Nil(t, resolved.Problem)
	require.Equal(t, ConfigSourceTemplate, resolved.Source)
	require.Equal(t, "edge-default", resolved.ServedTemplate)
	require.Equal(t, fleet.VersionHash([]byte(hubCfg.Templates[0].Source)), resolved.ServedTextHash)

	text := string(resolved.Bytes)
	assert.Contains(t, text, "host edge-01")
	assert.Contains(t, text, "domain region-west.example.net")
	assert.Equal(t, fleet.VersionHash(resolved.Bytes), resolved.Version)

	raw, err := res.ReadConfig("edge-01")
	require.NoError(t, err)
	assert.Equal(t, resolved.Bytes, raw)
}

// VALIDATES: spec-fleet-2 AC-3, AC-15 -- {{.Labels.site}} substitutes device
// labels, and punctuation (quotes, braces, semicolons) in a label value stays
// inside the single token without adding configuration statements.
func TestTemplateRenderLabels(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)

	hubCfg := &plugin.HubConfig{
		Templates: []plugin.HubTemplateConfig{{
			Name:   "edge-site",
			Source: "system {\n    host {{.DeviceName}};\n    domain {{.Labels.site}};\n}\n",
		}},
		Groups: []plugin.HubGroupConfig{{
			Name:     "site-group",
			Template: "edge-site",
		}},
		Servers: []plugin.HubServerConfig{{
			Name:    "central",
			Host:    "127.0.0.1",
			Port:    7791,
			Clients: map[string]string{"edge-01": tmplTestSecret, "edge-02": tmplTestSecret},
			ClientGroups: map[string]string{
				"edge-01": "site-group",
				"edge-02": "site-group",
			},
			ClientLabels: map[string]map[string]string{
				"edge-01": {"site": "london"},
				"edge-02": {"site": `bad"; host injected; #`},
			},
		}},
	}

	cat := NewTemplateCatalogue(nil, hubCfg, schema)
	res := NewTemplateResolver(cat, func(string) ([]byte, error) { return nil, fs.ErrNotExist })

	r1, err := res.Resolve("edge-01")
	require.NoError(t, err)
	require.Nil(t, r1.Problem)
	assert.Contains(t, string(r1.Bytes), "domain london")

	// Label holding quotes and semicolons must remain inside domain and never create a top-level host statement.
	r2, err := res.Resolve("edge-02")
	require.NoError(t, err)
	require.Nil(t, r2.Problem)
	parsed, err := config.NewParser(schema).Parse(string(r2.Bytes))
	require.NoError(t, err)
	sys := parsed.GetContainer("system")
	require.NotNil(t, sys)
	domain, ok := sys.Get("domain")
	require.True(t, ok)
	assert.Equal(t, `bad"; host injected; #`, domain)
	hostVal, _ := sys.Get("host")
	assert.Equal(t, "edge-02", hostVal)
}

// VALIDATES: spec-fleet-2 AC-8 -- missing label on config-fetch returns
// no-config with reason, label name, error audit entry, and deduplicates repeat fetches.
func TestTemplateRenderUndefinedVar(t *testing.T) {
	schema := tmplTestSchema(t)
	hubCfg := &plugin.HubConfig{
		Templates: []plugin.HubTemplateConfig{{
			Name:   "edge-site",
			Source: "system {\n    host {{.DeviceName}};\n    domain {{.Labels.site}};\n}\n",
		}},
		Groups: []plugin.HubGroupConfig{{
			Name:     "site-group",
			Template: "edge-site",
		}},
		Servers: []plugin.HubServerConfig{{
			Name:         "central",
			Host:         "127.0.0.1",
			Port:         7791,
			Clients:      map[string]string{testClientName: testClientSecret},
			ClientGroups: map[string]string{testClientName: "site-group"},
		}},
	}
	res := NewTemplateResolver(NewTemplateCatalogue(nil, hubCfg, schema), func(string) ([]byte, error) {
		return nil, fs.ErrNotExist
	})

	srv, err := NewManagedServer(ManagedServerConfig{
		Authority:     newTestCA(t),
		Store:         storage.CreateMemory(),
		Listeners:     []ManagedListener{{Addr: "127.0.0.1:0", Clients: map[string]string{testClientName: testClientSecret}}},
		ReadConfig:    res.ReadConfig,
		ResolveConfig: res.Resolve,
	})
	require.NoError(t, err)
	require.NoError(t, srv.Start(context.Background()))
	t.Cleanup(srv.Stop)

	mc := dialTestClient(t, srv.Addrs()[0].String(), testClientName, testClientSecret)
	resp := fetch(t, mc, "")
	assert.Equal(t, fleet.FetchStatusNoConfig, resp.Status)
	assert.Equal(t, fleet.NoConfigTemplateNotRendered, resp.Reason)
	assert.Equal(t, "site", resp.Label)
	assert.Empty(t, resp.Config)
	assert.Empty(t, resp.Version)

	// Repeat fetch with identical problem must NOT add a second audit entry.
	resp2 := fetch(t, mc, "")
	assert.Equal(t, fleet.FetchStatusNoConfig, resp2.Status)

	srv.Stop()
	entries := auditEntriesOfType(srv.audit.Query(allowAllAuditScope(), FleetAuditQuery{Device: testClientName}), FleetAuditConfigFetch)
	require.Len(t, entries, 1, "repeat identical template-not-rendered fetch must emit only one audit entry")
	assert.Equal(t, FleetAuditOutcomeError, entries[0].Outcome)
	assert.Equal(t, fleet.NoConfigTemplateNotRendered, entries[0].Metadata["reason"])
	assert.Equal(t, "edge-site", entries[0].Metadata["template"])
	assert.Equal(t, "site", entries[0].Metadata["label"])
}

// VALIDATES: spec-fleet-2 AC-11, AC-16 -- rendering with a $9$ secret is
// deterministic across renders and catalogs; identical renders share versions,
// different outputs produce distinct versions.
func TestTemplateRenderDeterministic(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)
	encoded, err := secret.Encode("shared-tunnel-secret-99")
	require.NoError(t, err)

	makeCfg := func() *plugin.HubConfig {
		src := "system {\n    host {{.Labels.shared}};\n}\nbus {\n    hub {\n        server peer {\n            ip 127.0.0.1;\n            port 17901;\n            secret \"" + encoded + "\";\n        }\n    }\n}\n"
		return &plugin.HubConfig{
			Templates: []plugin.HubTemplateConfig{{Name: "sec", Source: src}},
			Groups:    []plugin.HubGroupConfig{{Name: "g", Template: "sec"}},
			Servers: []plugin.HubServerConfig{{
				Name:    "central",
				Host:    "127.0.0.1",
				Port:    7791,
				Clients: map[string]string{"d1": tmplTestSecret, "d2": tmplTestSecret, "d3": tmplTestSecret},
				ClientGroups: map[string]string{
					"d1": "g", "d2": "g", "d3": "g",
				},
				ClientLabels: map[string]map[string]string{
					"d1": {"shared": "same-host"},
					"d2": {"shared": "same-host"},
					"d3": {"shared": "other-host"},
				},
			}},
		}
	}

	res1 := NewTemplateResolver(NewTemplateCatalogue(nil, makeCfg(), schema), func(string) ([]byte, error) { return nil, fs.ErrNotExist })
	res2 := NewTemplateResolver(NewTemplateCatalogue(nil, makeCfg(), schema), func(string) ([]byte, error) { return nil, fs.ErrNotExist })

	a1, err := res1.Resolve("d1")
	require.NoError(t, err)
	a2, err := res2.Resolve("d1")
	require.NoError(t, err)
	assert.Equal(t, a1.Bytes, a2.Bytes)
	assert.Equal(t, a1.Version, a2.Version)
	assert.Contains(t, string(a1.Bytes), encoded)

	b, err := res1.Resolve("d2")
	require.NoError(t, err)
	assert.Equal(t, a1.Version, b.Version, "identical rendered bytes must share version hash")

	c, err := res1.Resolve("d3")
	require.NoError(t, err)
	assert.NotEqual(t, a1.Version, c.Version, "distinct rendered bytes must have distinct version hash")
}

// VALIDATES: spec-fleet-2 AC-4 -- group member without direct blob gets template rendered.
func TestTemplateAwareConfigReader(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)
	src := "system {\n    host {{.DeviceName}};\n}\n"
	hubCfg := &plugin.HubConfig{
		Templates: []plugin.HubTemplateConfig{{Name: "edge-tmpl", Source: src}},
		Groups:    []plugin.HubGroupConfig{{Name: "edge-grp", Template: "edge-tmpl"}},
		Servers: []plugin.HubServerConfig{{
			Name:         "central",
			Host:         "127.0.0.1",
			Port:         7791,
			Clients:      map[string]string{"edge-01": tmplTestSecret, "unassigned": tmplTestSecret},
			ClientGroups: map[string]string{"edge-01": "edge-grp"},
		}},
	}
	res := NewTemplateResolver(NewTemplateCatalogue(nil, hubCfg, schema), func(string) ([]byte, error) { return nil, ErrClientConfigNotFound })

	r1, err := res.Resolve("edge-01")
	require.NoError(t, err)
	assert.Equal(t, ConfigSourceTemplate, r1.Source)
	assert.Equal(t, "edge-tmpl", r1.ServedTemplate)
	assert.Equal(t, fleet.VersionHash([]byte(src)), r1.ServedTextHash)

	r2, err := res.Resolve("unassigned")
	require.NoError(t, err)
	assert.Equal(t, ConfigSourceNone, r2.Source)
	assert.Nil(t, r2.Problem)
	_, err = res.ReadConfig("unassigned")
	assert.ErrorIs(t, err, ErrClientConfigNotFound)
}

// VALIDATES: spec-fleet-2 AC-5, AC-6 -- direct config wins both with and
// without a group (even when template has an error), and storage errors propagate.
func TestTemplateAwareConfigReaderDirectBlob(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)
	directBytes := []byte("system {\n    host direct-override;\n}\n")
	ioBoom := errors.New("disk read error")

	hubCfg := &plugin.HubConfig{
		Templates: []plugin.HubTemplateConfig{{
			Name:   "broken-for-missing-label",
			Source: "system {\n    host {{.Labels.missing}};\n}\n",
		}},
		Groups: []plugin.HubGroupConfig{{
			Name:     "g1",
			Template: "broken-for-missing-label",
		}},
		Servers: []plugin.HubServerConfig{{
			Name:         "central",
			Host:         "127.0.0.1",
			Port:         7791,
			Clients:      map[string]string{"edge-direct-in-group": tmplTestSecret, "edge-direct-no-group": tmplTestSecret, "edge-err": tmplTestSecret},
			ClientGroups: map[string]string{"edge-direct-in-group": "g1", "edge-err": "g1"},
		}},
	}

	readDirect := func(name string) ([]byte, error) {
		switch name {
		case "edge-direct-in-group", "edge-direct-no-group":
			return directBytes, nil
		case "edge-err":
			return nil, ioBoom
		default:
			return nil, fs.ErrNotExist
		}
	}
	res := NewTemplateResolver(NewTemplateCatalogue(nil, hubCfg, schema), readDirect)

	for _, name := range []string{"edge-direct-in-group", "edge-direct-no-group"} {
		got, err := res.Resolve(name)
		require.NoError(t, err, name)
		assert.Equal(t, ConfigSourceDirect, got.Source)
		assert.Equal(t, directBytes, got.Bytes)
		assert.Equal(t, fleet.VersionHash(directBytes), got.Version)
		assert.Empty(t, got.ServedTemplate)
		assert.Empty(t, got.ServedTextHash)
		assert.Nil(t, got.Problem)
	}

	_, err := res.Resolve("edge-err")
	require.ErrorIs(t, err, ioBoom, "non-NotExist storage error must propagate even with template assigned")
}

// VALIDATES: spec-fleet-2 AC-8, AC-27 -- no-config wire response, HeldVersion
// + SampleIntervalSeconds preservation, metric result=no-config, record state
// clearing on serve/current (and preservation on error), and audit dedup across
// error, reconnect, and restart.
func TestTemplateNoConfigAnswer(t *testing.T) {
	schema := tmplTestSchema(t)
	storeDir := t.TempDir()
	store, err := storage.Create(storeDir)
	require.NoError(t, err)
	storeClosed := false
	t.Cleanup(func() {
		if !storeClosed {
			_ = store.Close()
		}
	})

	const templateClient = testClientName
	const unassignedClient = testClient2Name
	const errClient = "edge-err"

	var currentLabelSite string
	var readFailErr error
	hubCfgFor := func(site string) *plugin.HubConfig {
		lbls := map[string]map[string]string{}
		if site != "" {
			lbls[templateClient] = map[string]string{"site": site}
		}
		return &plugin.HubConfig{
			Templates: []plugin.HubTemplateConfig{{
				Name:   "edge-site",
				Source: "system {\n    host {{.DeviceName}};\n    domain {{.Labels.site}};\n}\n",
			}},
			Groups: []plugin.HubGroupConfig{{Name: "g1", Template: "edge-site"}},
			Servers: []plugin.HubServerConfig{{
				Name: "central",
				Host: "127.0.0.1",
				Port: 7791,
				Clients: map[string]string{
					templateClient:   testClientSecret,
					unassignedClient: testClient2Secret,
					errClient:        tmplTestSecret,
				},
				ClientGroups: map[string]string{
					templateClient: "g1",
				},
				ClientLabels: lbls,
			}},
		}
	}

	reg := metrics.NewPrometheusRegistry()
	readDirect := func(name string) ([]byte, error) {
		if name == errClient && readFailErr != nil {
			return nil, readFailErr
		}
		return store.ReadFile(ClientConfigKey(name))
	}

	startSrv := func(st storage.Storage) *ManagedServer {
		res := NewTemplateResolver(NewTemplateCatalogue(nil, hubCfgFor(currentLabelSite), schema), readDirect)
		srv, srvErr := NewManagedServer(ManagedServerConfig{
			Authority: newTestCA(t),
			Store:     st,
			Metrics:   reg,
			History:   plugin.HubHistoryConfig{IntervalSeconds: 45, RetentionDays: 1, DeviceBudgetBytes: 1 << 20, HubBudgetBytes: 4 << 20},
			Listeners: []ManagedListener{{
				Addr: "127.0.0.1:0",
				Clients: map[string]string{
					templateClient:   testClientSecret,
					unassignedClient: testClient2Secret,
					errClient:        tmplTestSecret,
				},
			}},
			ReadConfig:    res.ReadConfig,
			ResolveConfig: res.Resolve,
		})
		require.NoError(t, srvErr)
		require.NoError(t, srv.Start(context.Background()))
		t.Cleanup(srv.Stop)
		return srv
	}

	deviceRecord := func(s *ManagedServer, name string) ManagedDeviceRecord {
		for _, dev := range s.snapshotDevices() {
			if dev.Name == name {
				return dev.ManagedDeviceRecord
			}
		}
		t.Fatalf("device %q not found in server snapshot", name)
		return ManagedDeviceRecord{}
	}

	srv := startSrv(store)
	addr := srv.Addrs()[0].String()

	// Seed a held record on templateClient; no-config answer must carry HeldVersion and omit DiscardVersion.
	heldCfg := []byte("system {\n    host local-edit;\n}\n")
	require.NoError(t, srv.svc.records.write(templateClient, HeldRecord{
		version:    fleet.VersionHash(heldCfg),
		config:     heldCfg,
		receivedAt: time.Now().UTC(),
	}))

	mcTmpl := dialTestClient(t, addr, templateClient, testClientSecret)
	mcNone := dialTestClient(t, addr, unassignedClient, testClient2Secret)

	// 1. Both reasons return no-config with HeldVersion & SampleIntervalSeconds.
	r1 := fetch(t, mcTmpl, "")
	assert.Equal(t, fleet.FetchStatusNoConfig, r1.Status)
	assert.Equal(t, fleet.NoConfigTemplateNotRendered, r1.Reason)
	assert.Equal(t, "site", r1.Label)
	assert.Equal(t, fleet.VersionHash(heldCfg), r1.HeldVersion)
	assert.Equal(t, 45, r1.SampleIntervalSeconds)
	assert.Empty(t, r1.DiscardVersion)

	rNone := fetch(t, mcNone, "")
	assert.Equal(t, fleet.FetchStatusNoConfig, rNone.Status)
	assert.Equal(t, fleet.NoConfigNothingAssigned, rNone.Reason)
	assert.Empty(t, rNone.Label)
	assert.Equal(t, 45, rNone.SampleIntervalSeconds)

	// 2. Metrics show result="no-config" = 2.
	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `ze_managed_config_fetch_total{result="no-config"} 2`)

	// 3. Record holds ManagedFetchNoConfig and problem; error preserves LastNoConfigReason/Problem.
	devRec := deviceRecord(srv, templateClient)
	assert.Equal(t, ManagedFetchNoConfig, devRec.LastFetchResult)
	assert.Equal(t, fleet.NoConfigTemplateNotRendered, devRec.LastNoConfigReason)
	assert.NotEmpty(t, devRec.LastNoConfigProblem)

	// Simulate an intervening storage failure on templateClient via injected readDirect error.
	errDirect := errors.New("temporary read failure")
	srv.mu.Lock()
	cConn := srv.devices[templateClient].conn
	srv.mu.Unlock()
	require.NoError(t, srv.recordFetch(templateClient, cConn, "", fleet.ConfigFetchResponse{}, errDirect))
	afterErr := deviceRecord(srv, templateClient)
	assert.Equal(t, ManagedFetchError, afterErr.LastFetchResult)
	assert.Equal(t, fleet.NoConfigTemplateNotRendered, afterErr.LastNoConfigReason)
	assert.Equal(t, devRec.LastNoConfigProblem, afterErr.LastNoConfigProblem)

	// 4. Restart server on the same store and reconnect: repeat no-config adds no second audit entry.
	srv.Stop()
	srv2 := startSrv(store)
	mcTmpl2 := dialTestClient(t, srv2.Addrs()[0].String(), templateClient, testClientSecret)
	_ = fetch(t, mcTmpl2, "")
	_ = fetch(t, dialTestClient(t, srv2.Addrs()[0].String(), unassignedClient, testClient2Secret), "")
	srv2.Stop()

	allFetches := auditEntriesOfType(srv2.audit.Query(allowAllAuditScope(), FleetAuditQuery{}), FleetAuditConfigFetch)
	assert.Len(t, allFetches, 1, "expected only 1 failed config.fetch audit entry (deduped over error + restart, none for nothing-assigned): %+v", allFetches)
	assert.Equal(t, templateClient, allFetches[0].Device)

	// 5. Assign label site -> served fetch carries template + text-hash metadata and clears LastNoConfigReason/Problem.
	currentLabelSite = "london"
	srv3 := startSrv(store)
	defer srv3.Stop()
	mcTmpl3 := dialTestClient(t, srv3.Addrs()[0].String(), templateClient, testClientSecret)
	servedResp := fetch(t, mcTmpl3, "")
	assert.NotEqual(t, fleet.FetchStatusNoConfig, servedResp.Status)
	rawCfg, decErr := base64.StdEncoding.DecodeString(servedResp.Config)
	require.NoError(t, decErr)
	assert.Contains(t, string(rawCfg), "domain london")

	afterServed := deviceRecord(srv3, templateClient)
	assert.Equal(t, ManagedFetchServed, afterServed.LastFetchResult)
	assert.Empty(t, afterServed.LastNoConfigReason)
	assert.Empty(t, afterServed.LastNoConfigProblem)

	// Also verify direct file fetch carries NO template / text-hash metadata.
	directBytes := []byte("system {\n    host err-direct;\n}\n")
	require.NoError(t, store.WriteFile(ClientConfigKey(errClient), directBytes, 0o600))
	mcErr := dialTestClient(t, srv3.Addrs()[0].String(), errClient, tmplTestSecret)
	_ = fetch(t, mcErr, "")

	// Wait for async audit flush by stopping srv3.
	srv3.Stop()
	tmplAudits := auditEntriesOfType(srv3.audit.Query(allowAllAuditScope(), FleetAuditQuery{Device: templateClient}), FleetAuditConfigFetch)
	var foundServed bool
	for _, e := range tmplAudits {
		if e.Outcome == FleetAuditOutcomeSuccess {
			foundServed = true
			assert.Equal(t, "edge-site", e.Metadata["template"])
			assert.Equal(t, fleet.VersionHash([]byte(hubCfgFor("london").Templates[0].Source)), e.Metadata["text-hash"])
		}
	}
	assert.True(t, foundServed)

	directAudits := auditEntriesOfType(srv3.audit.Query(allowAllAuditScope(), FleetAuditQuery{Device: errClient}), FleetAuditConfigFetch)
	require.NotEmpty(t, directAudits)
	assert.Empty(t, directAudits[0].Metadata["template"])
	assert.Empty(t, directAudits[0].Metadata["text-hash"])

	// 6. Real storage error leaves handleRequest returning an error, never no-config.
	store.Close() //nolint:errcheck // closed before restarting in-memory error check
	storeClosed = true
	readFailErr = errors.New("storage I/O failed")
	srvErr := startSrv(storage.CreateMemory())
	t.Cleanup(srvErr.Stop)
	mcFail := dialTestClient(t, srvErr.Addrs()[0].String(), errClient, tmplTestSecret)
	callCtx, callCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer callCancel()
	_, rpcErr := mcFail.CallRPC(callCtx, fleet.VerbConfigFetch, fleet.ConfigFetchRequest{})
	require.Error(t, rpcErr, "genuine storage failure must return an RPC error, never no-config")
}

// VALIDATES: spec-fleet-2 AC-12 (start half) -- NewTemplateCatalogue built from a
// ReadConfigForStart tree assigns a TemplateProblem to every affected device
// (bad source, bad template/group name, missing template/group, group disagreement)
// while healthy template devices and direct files still resolve cleanly.
func TestTemplateRefusedAtStart(t *testing.T) {
	t.Parallel()
	schema := tmplTestSchema(t)

	cfgText := `bus {
    hub {
        template good-t {
            source "system {\n    host {{.DeviceName}};\n}\n";
        }
        template bad-src {
            source "unknown-stmt-only foo;";
        }
        template -bad-name {
            source "system {\n    host {{.DeviceName}};\n}\n";
        }
        group good-g { template good-t; }
        group bad-src-g { template bad-src; }
        group bad-name-g { template -bad-name; }
        group -bad-grp { template good-t; }
        group missing-tmpl-g { template no-such; }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret "` + tmplTestSecret + `";
            client c-good { secret "` + tmplTestSecret + `"; group good-g; }
            client c-direct { secret "` + tmplTestSecret + `"; group bad-src-g; }
            client c-bad-src { secret "` + tmplTestSecret + `"; group bad-src-g; }
            client c-bad-tname { secret "` + tmplTestSecret + `"; group bad-name-g; }
            client c-bad-gname { secret "` + tmplTestSecret + `"; group -bad-grp; }
            client c-miss-tmpl { secret "` + tmplTestSecret + `"; group missing-tmpl-g; }
            client c-miss-grp { secret "` + tmplTestSecret + `"; group no-such-g; }
            client c-disagree { secret "` + tmplTestSecret + `"; group good-g; }
        }
        server s2 {
            ip 127.0.0.1;
            port 7792;
            secret "` + tmplTestSecret + `";
            client c-disagree { secret "` + tmplTestSecret + `"; group bad-src-g; }
        }
    }
}
`
	startRes, err := config.ReadConfigForStart(cfgText, "start.conf", nil)
	require.NoError(t, err)
	hubCfg, err := config.ExtractHubConfig(startRes.Tree)
	require.NoError(t, err)

	cat := NewTemplateCatalogue(startRes.Tree, &hubCfg, schema)
	directCfg := []byte("system {\n    host direct-wins;\n}\n")
	res := NewTemplateResolver(cat, func(name string) ([]byte, error) {
		if name == "c-direct" {
			return directCfg, nil
		}
		return nil, fs.ErrNotExist
	})

	okRes, err := res.Resolve("c-good")
	require.NoError(t, err)
	require.Nil(t, okRes.Problem)
	assert.Equal(t, ConfigSourceTemplate, okRes.Source)

	directRes, err := res.Resolve("c-direct")
	require.NoError(t, err)
	require.Nil(t, directRes.Problem)
	assert.Equal(t, ConfigSourceDirect, directRes.Source)

	for _, affected := range []string{"c-bad-src", "c-bad-tname", "c-bad-gname", "c-miss-tmpl", "c-miss-grp", "c-disagree"} {
		got, err := res.Resolve(affected)
		require.NoError(t, err, affected)
		assert.Equal(t, ConfigSourceNone, got.Source, affected)
		require.NotNil(t, got.Problem, "device %s must have a TemplateProblem", affected)
		assert.NotEmpty(t, got.Problem.Problem, affected)
	}
}
