// Design: docs/architecture/fleet-config.md -- four closed blocks registered for hub templates and groups
// Related: register.go -- RegisterClosedBlock calls for bus/hub/template[*], group[*], group[*]/template, server[*]/client[*]/group

package managed

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/config"
)

// VALIDATES: spec-fleet-2 AC-12 -- managed's init() registers the four closed
// blocks so ReadConfigForStart with real init registrations keeps bus/hub/server
// running when a template source, group ref, client group ref, or disagreement fails.
func TestTemplateClosedBlocks(t *testing.T) {
	const tok = "closed-block-test-token-0123456789abcdef01234567"
	cfg := fmt.Sprintf(`bus {
    hub {
        template good {
            source "system {\n    host {{.DeviceName}};\n}";
        }
        template bad {
            source "unknown-statement-xyz 1;";
        }
        group missing-ref {
            template does-not-exist;
        }
        server s1 {
            ip 127.0.0.1;
            port 7791;
            secret %q;
            client c-good { secret %q; }
            client c-bad { secret %q; group nope; }
        }
    }
}`, tok, tok, tok)

	res, err := config.ReadConfigForStart(cfg, filepath.Join(t.TempDir(), "start.conf"), nil)
	require.NoError(t, err)
	hubContainer := res.Tree.GetContainerPath("bus/hub")
	require.NotNil(t, hubContainer)
	require.Len(t, hubContainer.GetListOrdered("server"), 1)

	byPath := make(map[string]config.ExcludedBlock, len(res.ExcludedBlocks))
	for _, ex := range res.ExcludedBlocks {
		byPath[ex.Path] = ex
	}
	for _, want := range []string{
		"bus/hub/template[bad]",
		"bus/hub/group[missing-ref]/template",
		"bus/hub/server[s1]/client[c-bad]/group",
	} {
		ex, ok := byPath[want]
		require.True(t, ok, "expected excluded closed block %q in %v", want, byPath)
		assert.NotEmpty(t, ex.KeptEffect)
	}
}
