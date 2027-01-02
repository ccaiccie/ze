package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/ze-software/ze/internal/component/bgp/plugins/softver/yang"
	_ "github.com/ze-software/ze/internal/component/bgp/yang"
)

func TestSubtreesEqualWithComments(t *testing.T) {
	schema, err := YANGSchema()
	require.NoError(t, err)

	baseText := `# root head
bgp {
	router-id 1.2.3.4
	session {
		asn {
			local 65000
		}
	}
	peer upstream {
		description transit
	}
	filter {
		import {
			filters alpha
			inactive: filters beta
			final accept
		}
	}
}
`
	cases := []struct {
		name string
		text string
	}{
		{
			name: "leaf_leading_comment",
			text: "# root head\nbgp {\n\t# primary router id\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream {\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta\n\t\t\tfinal accept\n\t\t}\n\t}\n}\n",
		},
		{
			name: "leaf_trailing_comment",
			text: "# root head\nbgp {\n\trouter-id 1.2.3.4 # loopback\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream {\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta\n\t\t\tfinal accept\n\t\t}\n\t}\n}\n",
		},
		{
			name: "block_opening_head_and_closing_comment",
			text: "# root head\nbgp { # open\n\t# head inside bgp\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream {\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta\n\t\t\tfinal accept\n\t\t}\n\t}\n\t# closing inside bgp\n} # after bgp\n",
		},
		{
			name: "list_entry_comment",
			text: "# root head\nbgp {\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream { # transit\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta\n\t\t\tfinal accept\n\t\t}\n\t}\n}\n",
		},
		{
			name: "inactive_leaflist_member_comment",
			text: "# root head\nbgp {\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream {\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta # temporarily suppressed\n\t\t\tfinal accept\n\t\t}\n\t}\n}\n",
		},
		{
			name: "root_head_comment_changed",
			text: "# updated head\nbgp {\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n\tpeer upstream {\n\t\tdescription transit\n\t}\n\tfilter {\n\t\timport {\n\t\t\tfilters alpha\n\t\t\tinactive: filters beta\n\t\t\tfinal accept\n\t\t}\n\t}\n}\n",
		},
	}

	base := parseTree(t, schema, baseText)
	assert.True(t, SubtreesEqualWithComments(base, base.Clone(), schema.root))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := parseTree(t, schema, tc.text)
			assert.True(t, SubtreesEqual(mod, base, schema.root), "plain SubtreesEqual must still ignore comments")
			assert.False(t, SubtreesEqualWithComments(mod, base, schema.root), "SubtreesEqualWithComments must detect comment change")
			assert.False(t, SubtreesEqualWithComments(base, mod, schema.root), "symmetry check must detect removed/changed comment")
		})
	}
}

func TestPruneUnchangedWithComments(t *testing.T) {
	schema, err := YANGSchema()
	require.NoError(t, err)

	baselineText := `bgp {
	router-id 1.2.3.4
	session {
		asn {
			local 65000
		}
	}
	peer upstream {
		description unchanged
	}
}
`
	modifiedText := `bgp {
	# added note for router-id
	router-id 1.2.3.4
	session {
		asn {
			local 65000
		}
	}
	peer upstream {
		description unchanged
	}
}
`
	base := parseTree(t, schema, baselineText)
	mod := parseTree(t, schema, modifiedText)

	plainMod := mod.Clone()
	PruneUnchanged(plainMod, base, schema)
	assert.Empty(t, Serialize(plainMod, schema))

	commentMod := mod.Clone()
	PruneUnchangedWithComments(commentMod, base, schema)
	outMod := Serialize(commentMod, schema)
	assert.Contains(t, outMod, "# added note for router-id")
	assert.Contains(t, outMod, "router-id 1.2.3.4")
	assert.NotContains(t, outMod, "local 65000")
	assert.NotContains(t, outMod, "upstream")

	commentBase := base.Clone()
	PruneUnchangedWithComments(commentBase, mod, schema)
	outBase := Serialize(commentBase, schema)
	assert.Contains(t, outBase, "router-id 1.2.3.4")
	assert.NotContains(t, outBase, "local 65000")
	assert.NotContains(t, outBase, "upstream")

	identA := mod.Clone()
	PruneUnchangedWithComments(identA, mod, schema)
	assert.Empty(t, Serialize(identA, schema))
}

func TestPruneUnchangedWithCommentsRetainsContainerBlockCommentChange(t *testing.T) {
	schema, err := YANGSchema()
	require.NoError(t, err)

	base := parseTree(t, schema, "bgp {\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n}\n")
	mod := parseTree(t, schema, "bgp {\n\trouter-id 1.2.3.4\n\t# explain session block\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n}\n")

	pruned := mod.Clone()
	PruneUnchangedWithComments(pruned, base, schema)
	out := Serialize(pruned, schema)
	assert.Contains(t, out, "# explain session block")
	assert.Contains(t, out, "session")
	assert.NotContains(t, out, "router-id 1.2.3.4")
	assert.NotContains(t, out, "local 65000")
}
