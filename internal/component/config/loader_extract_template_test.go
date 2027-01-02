// Design: docs/architecture/config/syntax.md -- hub template, group, and client assignment model
// Related: loader_extract.go -- ExtractHubConfig, ValidateHubTemplateModel, ValidHubTemplateOrGroupName

package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/plugin"
)

const (
	hubTemplateTestSecret = "super-secret-hub-client-token-0123456789abcdef"
	hubTemplateSampleSrc  = "system {\n    host {{.DeviceName}};\n}"
)

// VALIDATES: spec-fleet-2 AC-1, Model -- templates, groups, and per-client group
// assignments extract in config order, schema marks ze:config-template and
// ze:no-override sit on the real schema nodes, exact 256/1024 bounds pass while
// overflow refuses only entries past the bound in config order, and orphaned
// references after deleting a referenced template or group fail validation.
func TestExtractHubTemplates(t *testing.T) {
	schema, err := YANGSchema()
	require.NoError(t, err)

	srcNode, ok := schema.LookupTokenPath([]string{"bus", "hub", "template", "source"}).(*LeafNode)
	require.True(t, ok, "bus/hub/template/source must be a LeafNode")
	require.True(t, srcNode.ConfigTemplate, "bus/hub/template/source must carry ze:config-template")

	tmplList, ok := schema.LookupTokenPath([]string{"bus", "hub", "template"}).(*ListNode)
	require.True(t, ok, "bus/hub/template must be a ListNode")
	require.True(t, tmplList.NoOverride, "bus/hub/template must carry ze:no-override")

	grpList, ok := schema.LookupTokenPath([]string{"bus", "hub", "group"}).(*ListNode)
	require.True(t, ok, "bus/hub/group must be a ListNode")
	require.True(t, grpList.NoOverride, "bus/hub/group must carry ze:no-override")

	cfgText := fmt.Sprintf(`bus {
    hub {
        template base {
            source %s;
        }
        template spare {
            source "system {\n    host spare;\n}";
        }
        group edge-west {
            template base;
        }
        group empty-grp {
        }
        server central {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client edge-01 {
                secret %q;
                group edge-west;
            }
            client edge-02 {
                secret %q;
            }
        }
    }
}`, QuoteIfNeeded(hubTemplateSampleSrc), hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret)

	res, err := ReadConfig(cfgText, filepath.Join(t.TempDir(), "hub.conf"), nil)
	require.NoError(t, err)
	hub, err := ExtractHubConfig(res.Tree)
	require.NoError(t, err)

	require.Equal(t, []plugin.HubTemplateConfig{
		{Name: "base", Source: hubTemplateSampleSrc},
		{Name: "spare", Source: "system {\n    host spare;\n}"},
	}, hub.Templates)
	require.Equal(t, []plugin.HubGroupConfig{
		{Name: "edge-west", Template: "base"},
		{Name: "empty-grp"},
	}, hub.Groups)
	require.Len(t, hub.Servers, 1)
	require.Equal(t, map[string]string{"edge-01": "edge-west"}, hub.Servers[0].ClientGroups)

	// Deleting a referenced template or group leaves an invalid reference refused by strict validation.
	noTmplTree := res.Tree.Clone()
	require.True(t, noTmplTree.RemovePath("bus/hub/template[base]"))
	_, valErr := ReadConfig(Serialize(noTmplTree, schema), filepath.Join(t.TempDir(), "no-tmpl.conf"), nil)
	require.Error(t, valErr, "deleting a referenced template must fail validation")

	noGrpTree := res.Tree.Clone()
	require.True(t, noGrpTree.RemovePath("bus/hub/group[edge-west]"))
	_, valErr = ReadConfig(Serialize(noGrpTree, schema), filepath.Join(t.TempDir(), "no-grp.conf"), nil)
	require.Error(t, valErr, "deleting a referenced group must fail validation")

	// Bounds: 256 templates and 1024 groups succeed; 257th / 1025th fail only excess entries in config order.
	var sb strings.Builder
	sb.WriteString("bus {\n    hub {\n")
	for i := range plugin.HubTemplatesMax + 2 {
		fmt.Fprintf(&sb, "        template t-%04d { source \"system {\\n    host n;\\n}\"; }\n", i)
	}
	for i := range plugin.HubGroupsMax + 2 {
		fmt.Fprintf(&sb, "        group g-%04d { template t-0000; }\n", i)
	}
	sb.WriteString("    }\n}\n")

	overTree, err := NewParser(schema).Parse(sb.String())
	require.NoError(t, err, "parser itself must accept >256 templates and >1024 groups so start keeps the hub")
	failures := ValidateHubTemplateModel(overTree)
	require.Len(t, failures, 4, "only the 2 excess templates and 2 excess groups past bounds should be refused")
	assert.Equal(t, "bus/hub/template[t-0256]", failures[0].BlockPath)
	assert.Equal(t, "bus/hub/template[t-0257]", failures[1].BlockPath)
	assert.Equal(t, "bus/hub/group[g-1024]", failures[2].BlockPath)
	assert.Equal(t, "bus/hub/group[g-1025]", failures[3].BlockPath)

	// Exact bounds (256 templates, 1024 groups) pass cleanly.
	var exactSB strings.Builder
	exactSB.WriteString("bus {\n    hub {\n")
	for i := range plugin.HubTemplatesMax {
		fmt.Fprintf(&exactSB, "        template t-%04d { source \"system {\\n    host n;\\n}\"; }\n", i)
	}
	for i := range plugin.HubGroupsMax {
		fmt.Fprintf(&exactSB, "        group g-%04d { template t-0000; }\n", i)
	}
	exactSB.WriteString("    }\n}\n")
	_, err = ReadConfig(exactSB.String(), filepath.Join(t.TempDir(), "exact.conf"), nil)
	require.NoError(t, err)
}

// VALIDATES: spec-fleet-2 -- FirstPass accepts a hub template holding full-schema
// statements outside the plugin-only schema, while strict full validation still checks it.
func TestFirstPassAcceptsHubTemplate(t *testing.T) {
	// system host sits outside PluginOnlySchema but inside full YANGSchema.
	fullValid := fmt.Sprintf(`bus {
    hub {
        template edge {
            source %s;
        }
    }
}`, QuoteIfNeeded(hubTemplateSampleSrc))

	_, err := FirstPass(fullValid, filepath.Join(t.TempDir(), "first.conf"), nil)
	require.NoError(t, err)

	fullBadStmt := `bus {
    hub {
        template bad {
            source "no-such-top-level-statement foo;";
        }
    }
}`
	_, err = FirstPass(fullBadStmt, filepath.Join(t.TempDir(), "first-bad.conf"), nil)
	require.NoError(t, err, "FirstPass does not judge statements inside a template source")
	_, err = ReadConfig(fullBadStmt, filepath.Join(t.TempDir(), "first-bad.conf"), nil)
	require.Error(t, err, "full load must refuse an unknown statement inside template source")
}

// VALIDATES: spec-fleet-2 AC-12 -- ValidateHubTemplateModel refuses group
// disagreement across server blocks at the later block's group leaf, missing
// template on group, and missing group on client; strict load refuses the text;
// ExtractHubConfig never fails for any of them.
func TestExtractHubGroupDisagreement(t *testing.T) {
	schema, err := YANGSchema()
	require.NoError(t, err)

	disagreeCfg := fmt.Sprintf(`bus {
    hub {
        template base { source %s; }
        group g1 { template base; }
        group g2 { template base; }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client edge-01 { secret %q; group g1; }
        }
        server s2 {
            ip 127.0.0.1;
            port 7792;
            secret %q;
            client edge-01 { secret %q; group g2; }
        }
    }
}`, QuoteIfNeeded(hubTemplateSampleSrc), hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret)

	tree, err := NewParser(schema).Parse(disagreeCfg)
	require.NoError(t, err)
	hub, err := ExtractHubConfig(tree)
	require.NoError(t, err, "ExtractHubConfig must never refuse group disagreement")
	require.Len(t, hub.Servers, 2)

	failures := ValidateHubTemplateModel(tree)
	require.Len(t, failures, 1)
	require.Equal(t, "bus/hub/server[s2]/client[edge-01]/group", failures[0].BlockPath)
	require.ErrorContains(t, failures[0].Err, "edge-01")
	require.ErrorContains(t, failures[0].Err, "s1")
	require.ErrorContains(t, failures[0].Err, "s2")
	require.ErrorContains(t, failures[0].Err, "set bus hub server s2 client edge-01 group g1")

	_, err = ReadConfig(disagreeCfg, filepath.Join(t.TempDir(), "disagree.conf"), nil)
	require.Error(t, err, "strict ReadConfig must refuse client group disagreement")

	// Also check agreement across presence vs absence ("none" vs g1 -> fix deletes group on later block).
	absentVsSet := fmt.Sprintf(`bus {
    hub {
        template base { source %s; }
        group g1 { template base; }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client edge-01 { secret %q; }
        }
        server s2 {
            ip 127.0.0.1;
            port 7792;
            secret %q;
            client edge-01 { secret %q; group g1; }
        }
    }
}`, QuoteIfNeeded(hubTemplateSampleSrc), hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret)

	tree2, err := NewParser(schema).Parse(absentVsSet)
	require.NoError(t, err)
	failures2 := ValidateHubTemplateModel(tree2)
	require.Len(t, failures2, 1)
	require.Equal(t, "bus/hub/server[s2]/client[edge-01]/group", failures2[0].BlockPath)
	require.ErrorContains(t, failures2[0].Err, "delete bus hub server s2 client edge-01 group")

	// Missing template & missing group: ExtractHubConfig succeeds, ValidateHubTemplateModel & strict ReadConfig refuse.
	missingRefCfg := fmt.Sprintf(`bus {
    hub {
        group g-missing-tmpl { template no-such-tmpl; }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client edge-01 { secret %q; group no-such-group; }
        }
    }
}`, hubTemplateTestSecret, hubTemplateTestSecret)

	tree3, err := NewParser(schema).Parse(missingRefCfg)
	require.NoError(t, err)
	_, err = ExtractHubConfig(tree3)
	require.NoError(t, err)
	failures3 := ValidateHubTemplateModel(tree3)
	require.Len(t, failures3, 2)
	require.Equal(t, "bus/hub/group[g-missing-tmpl]/template", failures3[0].BlockPath)
	require.Equal(t, "bus/hub/server[s1]/client[edge-01]/group", failures3[1].BlockPath)
	_, err = ReadConfig(missingRefCfg, filepath.Join(t.TempDir(), "missing.conf"), nil)
	require.Error(t, err)
}

// VALIDATES: spec-fleet-2 AC-12 at start -- with the four closed blocks and
// bus/hub/server[*] registered, ReadConfigForStart keeps the hub server block,
// healthy templates/groups/clients, and records each template/group refusal in
// ExcludedBlocks with a non-empty KeptEffect while keeping every closed block in
// the returned tree.
func TestTemplateStartKeepsHub(t *testing.T) {
	t.Cleanup(snapshotServiceBlocks())
	require.NoError(t, RegisterServiceBlock("bus/hub/server[*]", "managed fleet server"))
	require.NoError(t, RegisterClosedBlock("bus/hub/template[*]", "managed fleet template", "kept effect template"))
	require.NoError(t, RegisterClosedBlock("bus/hub/group[*]", "managed fleet group", "kept effect group"))
	require.NoError(t, RegisterClosedBlock("bus/hub/group[*]/template", "managed fleet group", "kept effect group template"))
	require.NoError(t, RegisterClosedBlock("bus/hub/server[*]/client[*]/group", "managed fleet client", "kept effect client group"))

	// Build a start config containing: bad template source, bad template name,
	// bad group name, missing template ref on group, missing group ref on client,
	// group disagreement across server blocks, and healthy server/template/client.
	cfgText := fmt.Sprintf(`bus {
    hub {
        template good {
            source %s;
        }
        template bad-src {
            source "unknown-stmt-only foo;";
        }
        template -badname {
            source %s;
        }
        group good-grp {
            template good;
        }
        group _badgrp {
            template good;
        }
        group missing-tmpl-grp {
            template nope;
        }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client good-client { secret %q; group good-grp; }
            client missing-grp-client { secret %q; group no-grp; }
            client disagree-client { secret %q; group good-grp; }
        }
        server s2 {
            ip 127.0.0.1;
            port 7792;
            secret %q;
            client disagree-client { secret %q; }
        }
    }
}`, QuoteIfNeeded(hubTemplateSampleSrc), QuoteIfNeeded(hubTemplateSampleSrc),
		hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret,
		hubTemplateTestSecret, hubTemplateTestSecret, hubTemplateTestSecret)

	res, err := ReadConfigForStart(cfgText, filepath.Join(t.TempDir(), "start.conf"), nil)
	require.NoError(t, err, "template/group failures at start must keep the hub and other services up")
	require.NotNil(t, res.Tree.GetContainerPath("bus/hub"))
	require.Len(t, res.Tree.GetContainerPath("bus/hub").GetListOrdered("server"), 2, "both hub servers must stay in the tree")

	byPath := make(map[string]ExcludedBlock, len(res.ExcludedBlocks))
	for _, ex := range res.ExcludedBlocks {
		byPath[ex.Path] = ex
		require.NotEmpty(t, ex.KeptEffect, "every template/group block stays kept: %+v", ex)
	}
	wantPaths := []string{
		"bus/hub/template[bad-src]",
		"bus/hub/template[-badname]",
		"bus/hub/group[_badgrp]",
		"bus/hub/group[missing-tmpl-grp]/template",
		"bus/hub/server[s1]/client[missing-grp-client]/group",
		"bus/hub/server[s2]/client[disagree-client]/group",
	}
	for _, p := range wantPaths {
		_, ok := byPath[p]
		assert.True(t, ok, "expected excluded block %q in %v", p, byPath)
	}
	// Good template, good group, and good client stay unexcluded and still exist in tree.
	assert.NotContains(t, byPath, "bus/hub/template[good]")
	assert.NotContains(t, byPath, "bus/hub/group[good-grp]")
	assert.NotContains(t, byPath, "bus/hub/server[s1]/client[good-client]/group")
	hub, err := ExtractHubConfig(res.Tree)
	require.NoError(t, err)
	require.NotNil(t, res.Tree.GetContainerPath("bus/hub").GetList("template")["bad-src"], "closed blocks remain in tree")
	require.Len(t, hub.Servers, 2)
}

// VALIDATES: spec-fleet-2 Model -- template and group names accept 1..64 ASCII
// letters, digits, '.', '_' and '-' starting with a letter or digit, and refuse
// every other character class or length.
func TestTemplateNameRule(t *testing.T) {
	max64 := "a" + strings.Repeat("b0._-", 12) + "cde"
	require.Len(t, max64, 64)

	valid := []string{
		"a",
		"0",
		"Z",
		"edge-default_v1.2",
		max64,
	}
	for _, name := range valid {
		assert.True(t, ValidHubTemplateOrGroupName(name), "expected valid name %q", name)
	}

	invalid := []string{
		"",
		max64 + "x", // 65 chars
		".leading-dot",
		"_leading-under",
		"-leading-dash",
		"has space",
		"has/slash",
		"bad:colon",
		"café", // non-ASCII
	}
	for _, name := range invalid {
		assert.False(t, ValidHubTemplateOrGroupName(name), "expected invalid name %q", name)
	}
}
