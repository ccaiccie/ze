package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyShowPipesCompareComments(t *testing.T) {
	for _, tc := range []struct {
		name         string
		tokens       []string
		wantTarget   string
		wantComments bool
		wantDefault  bool
	}{
		{"bare_compare", []string{"compare"}, srcConfirmed, false, true},
		{"compare_comments", []string{"compare", "comments"}, srcConfirmed, true, false},
		{"compare_committed_comments", []string{"compare", "committed", "comments"}, "committed", true, false},
		{"compare_saved_comments", []string{"compare", "saved", "comments"}, srcSaved, true, false},
		{"compare_rollback_n_comments", []string{"compare", "rollback", "2", "comments"}, "rollback 2", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filters := ParsePipeFilters(CommandWords{tokens: tc.tokens})
			opts, err := ClassifyShowPipes(filters)
			require.NoError(t, err)
			assert.Equal(t, tc.wantTarget, opts.CompareTarget)
			assert.Equal(t, tc.wantComments, opts.CompareComments)
			assert.Equal(t, tc.wantDefault, opts.CompareDefault)
		})
	}
}

func TestCompleteCompareCommentsPipe(t *testing.T) {
	wordsOf := func(cs []Completion) []string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = c.Text
		}
		return out
	}

	root := wordsOf(completePipeFilter(showPipeFilters, []string{"compare"}, true))
	assert.Contains(t, root, "committed")
	assert.Contains(t, root, "comments")

	afterTarget := wordsOf(completePipeFilter(showPipeFilters, []string{"compare", "committed"}, true))
	assert.Equal(t, []string{"comments"}, afterTarget)

	afterRollbackWord := completePipeFilter(showPipeFilters, []string{"compare", "rollback"}, true)
	assert.Empty(t, afterRollbackWord)

	afterRollbackNum := wordsOf(completePipeFilter(showPipeFilters, []string{"compare", "rollback", "1"}, true))
	assert.Equal(t, []string{"comments"}, afterRollbackNum)

	afterComments := completePipeFilter(showPipeFilters, []string{"compare", "comments"}, true)
	assert.Empty(t, afterComments)
}

func TestCmdShowPipeCompareCommentsEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "test.conf")
	committedCfg := "bgp {\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n}\n"
	commentedCfg := "bgp {\n\t# primary loopback router-id\n\trouter-id 1.2.3.4\n\tsession {\n\t\tasn {\n\t\t\tlocal 65000\n\t\t}\n\t}\n}\n"
	require.NoError(t, os.WriteFile(configPath, []byte(committedCfg), 0o600))

	store := newTestTreeStore(t, configPath)
	ed, err := NewEditorWithStorage(store, configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ed.Close() }) //nolint:errcheck,gosec // test cleanup

	model, err := NewModel(ed, FilesystemAuthorityOperatorLocal)
	require.NoError(t, err)
	parsed, err := ed.ParseLoad(commentedCfg, nil)
	require.NoError(t, err)
	ed.tree = parsed
	ed.treeValid = true

	plainRes, err := model.cmdShowPipe(nil, []PipeFilter{{Type: cmdCompare, Arg: "committed"}})
	require.NoError(t, err)
	require.NotNil(t, plainRes.configView)
	assert.Empty(t, plainRes.configView.content, "default compare ignores comment-only changes")
	assert.False(t, plainRes.configView.includeComments)

	for _, filter := range []PipeFilter{
		{Type: cmdCompare, Arg: "comments"},
		{Type: cmdCompare, Arg: "committed comments"},
	} {
		res, err := model.cmdShowPipe(nil, []PipeFilter{filter})
		require.NoError(t, err)
		require.NotNil(t, res.configView)
		assert.True(t, res.configView.includeComments)
		assert.Contains(t, res.configView.content, "# primary loopback router-id")
		assert.Contains(t, res.configView.content, "router-id 1.2.3.4")
		assert.NotContains(t, res.configView.content, "local 65000")

		model.setViewportData(*res.configView)
		assert.Contains(t, model.viewportContent, "# primary loopback router-id")
	}
}
