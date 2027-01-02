// Design: docs/architecture/fleet-config.md -- immutable hub template catalog and config resolver
// Related: managed.go -- ManagedConfigService reads effective device configuration via the resolver
// Related: managed_serve.go -- ManagedServer answers no-config when resolution yields a problem or nothing assigned

package hub

import (
	"errors"
	"io/fs"
	"maps"
	"strings"
	"sync/atomic"

	"github.com/ze-software/ze/internal/component/config"
	plugin "github.com/ze-software/ze/internal/component/plugin"
	"github.com/ze-software/ze/internal/core/opererr"
	"github.com/ze-software/ze/internal/core/textbuf"
	"github.com/ze-software/ze/pkg/fleet"
)

// Configuration source kinds reported for managed device assignment.
const (
	ConfigSourceDirect   = "direct"
	ConfigSourceTemplate = "template"
	ConfigSourceNone     = "none"
)

// TemplateProblem describes why a template or assignment cannot serve a
// device configuration. Problem and Fix never quote secrets or label values.
type TemplateProblem struct {
	Problem      string
	Template     string
	Line         int
	MissingLabel string
	Fix          string
	Err          error
}

// Error returns the structured problem text.
func (p *TemplateProblem) Error() string {
	if p == nil {
		return ""
	}
	return p.Problem
}

// Unwrap returns the underlying error when present.
func (p *TemplateProblem) Unwrap() error {
	if p == nil {
		return nil
	}
	return p.Err
}

// ResolvedConfig is one device's resolved configuration decision from the
// hub's active catalog and direct configuration store.
type ResolvedConfig struct {
	Bytes            []byte
	Version          string
	Source           string
	Group            string
	AssignedTemplate string
	ServedTemplate   string
	ServedTextHash   string
	Problem          *TemplateProblem
}

// ResolvedConfigReader resolves a device's effective configuration decision.
type ResolvedConfigReader func(name string) (ResolvedConfig, error)

type templateEntry struct {
	Name     string
	Source   string
	TextHash string
	Refusal  *TemplateProblem
}

type groupEntry struct {
	Name     string
	Template string
	Refusal  *TemplateProblem
}

type clientTemplateEntry struct {
	Name    string
	Group   string
	Labels  map[string]string
	Refusal *TemplateProblem
}

// TemplateCatalogue holds an immutable snapshot of templates, groups, client
// assignments, and any validation/start refusals attached to each entry.
type TemplateCatalogue struct {
	schema        *config.Schema
	templates     map[string]*templateEntry
	templateOrder []string
	groups        map[string]*groupEntry
	groupOrder    []string
	clients       map[string]*clientTemplateEntry
}

// TemplateResolver resolves effective device configurations from an atomic
// catalog and direct configuration reader.
type TemplateResolver struct {
	active     atomic.Pointer[TemplateCatalogue]
	previous   atomic.Pointer[TemplateCatalogue]
	readDirect ConfigReader
}

// NewTemplateResolver constructs a TemplateResolver starting on cat.
func NewTemplateResolver(cat *TemplateCatalogue, readDirect ConfigReader) *TemplateResolver {
	if cat == nil {
		cat = NewTemplateCatalogue(nil, nil, nil)
	}
	r := &TemplateResolver{readDirect: readDirect}
	r.active.Store(cat)
	return r
}

// Active returns the currently published immutable catalog.
func (r *TemplateResolver) Active() *TemplateCatalogue {
	if r == nil {
		return nil
	}
	return r.active.Load()
}

// Previous returns the previously published catalog retained for diff bases.
func (r *TemplateResolver) Previous() *TemplateCatalogue {
	if r == nil {
		return nil
	}
	return r.previous.Load()
}

// Resolve answers the effective configuration of device name using the
// resolver's configured direct-file reader.
func (r *TemplateResolver) Resolve(name string) (ResolvedConfig, error) {
	if r == nil {
		return ResolvedConfig{Source: ConfigSourceNone}, nil
	}
	return r.ResolveWithDirect(name, r.readDirect)
}

func unknownGroupProblem(clientName, groupName, fix string) *TemplateProblem {
	var pb textbuf.Buffer
	pb.Str("hub client ").Str(clientName).Str(" names unknown group ").Str(groupName)
	return &TemplateProblem{
		Problem: pb.String(),
		Fix:     fix,
	}
}

func unknownTemplateProblem(groupName, tmplName, fix string) *TemplateProblem {
	var pb textbuf.Buffer
	pb.Str("hub group ").Str(groupName).Str(" names unknown template ").Str(tmplName)
	return &TemplateProblem{
		Problem:  pb.String(),
		Template: tmplName,
		Fix:      fix,
	}
}

// ResolveWithDirect answers the effective configuration of device name using
// an explicit direct-file reader (e.g., guarded store read under a lock).
func (r *TemplateResolver) ResolveWithDirect(name string, readDirect ConfigReader) (ResolvedConfig, error) {
	cat := r.Active()
	var group, assignedTmpl string
	var cl *clientTemplateEntry
	if cat != nil {
		cl = cat.clients[name]
		if cl != nil {
			group = cl.Group
			if grp := cat.groups[group]; grp != nil {
				assignedTmpl = grp.Template
			}
		}
	}

	data, ok, err := readDirectConfig(name, readDirect)
	if err != nil {
		return ResolvedConfig{}, err
	}
	if ok {
		return ResolvedConfig{
			Bytes:            data,
			Version:          fleet.VersionHash(data),
			Source:           ConfigSourceDirect,
			Group:            group,
			AssignedTemplate: assignedTmpl,
		}, nil
	}

	return resolveTemplateAssignment(cat, name, cl), nil
}

func resolveTemplateAssignment(cat *TemplateCatalogue, name string, cl *clientTemplateEntry) ResolvedConfig {
	// refuse-by-default: guards ManagedConfigService.handleConfigFetchWithMeta -- absent client declaration returns Source=ConfigSourceNone, which becomes no-config (nothing-assigned).
	if cl == nil {
		return ResolvedConfig{Source: ConfigSourceNone}
	}
	if cl.Refusal != nil {
		assigned := ""
		if grp := cat.groups[cl.Group]; grp != nil {
			assigned = grp.Template
		}
		return ResolvedConfig{
			Source:           ConfigSourceNone,
			Group:            cl.Group,
			AssignedTemplate: assigned,
			Problem:          cl.Refusal,
		}
	}
	if cl.Group == "" {
		return ResolvedConfig{Source: ConfigSourceNone}
	}
	grp := cat.groups[cl.Group]
	// refuse-by-default: guards ManagedConfigService.handleConfigFetchWithMeta -- missing group sets Problem rather than serving partial or empty bytes.
	if grp == nil {
		return ResolvedConfig{
			Source:  ConfigSourceNone,
			Group:   cl.Group,
			Problem: unknownGroupProblem(name, cl.Group, "set bus hub group "+cl.Group+" template <template>"),
		}
	}
	if grp.Refusal != nil {
		return ResolvedConfig{
			Source:           ConfigSourceNone,
			Group:            cl.Group,
			AssignedTemplate: grp.Template,
			Problem:          grp.Refusal,
		}
	}
	if grp.Template == "" {
		return ResolvedConfig{Source: ConfigSourceNone, Group: cl.Group}
	}
	tmpl := cat.templates[grp.Template]
	// refuse-by-default: guards ManagedConfigService.handleConfigFetchWithMeta -- missing template sets Problem rather than serving partial or empty bytes.
	if tmpl == nil {
		return ResolvedConfig{
			Source:           ConfigSourceNone,
			Group:            cl.Group,
			AssignedTemplate: grp.Template,
			Problem:          unknownTemplateProblem(cl.Group, grp.Template, "set bus hub template "+grp.Template+" source <text>"),
		}
	}
	if tmpl.Refusal != nil {
		return ResolvedConfig{
			Source:           ConfigSourceNone,
			Group:            cl.Group,
			AssignedTemplate: tmpl.Name,
			Problem:          tmpl.Refusal,
		}
	}

	bytesOut, problem := renderDeviceTemplate(tmpl, cat.schema, name, cl)
	if problem != nil {
		return ResolvedConfig{
			Source:           ConfigSourceNone,
			Group:            cl.Group,
			AssignedTemplate: tmpl.Name,
			Problem:          problem,
		}
	}
	return ResolvedConfig{
		Bytes:            bytesOut,
		Version:          fleet.VersionHash(bytesOut),
		Source:           ConfigSourceTemplate,
		Group:            cl.Group,
		AssignedTemplate: tmpl.Name,
		ServedTemplate:   tmpl.Name,
		ServedTextHash:   tmpl.TextHash,
	}
}

func readDirectConfig(name string, readDirect ConfigReader) ([]byte, bool, error) {
	if readDirect == nil {
		return nil, false, nil
	}
	data, err := readDirect(name)
	if err == nil {
		return data, true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil //nolint:nilerr // missing direct file falls through to template resolution
	}
	if errors.Is(err, ErrClientConfigNotFound) {
		return nil, false, nil //nolint:nilerr // missing direct file falls through to template resolution
	}
	return nil, false, err
}

func renderDeviceTemplate(tmpl *templateEntry, schema *config.Schema, name string, cl *clientTemplateEntry) ([]byte, *TemplateProblem) {
	rendered, err := config.RenderTemplate(tmpl.Source, schema, config.TemplateValues{
		DeviceName: name,
		Group:      cl.Group,
		Labels:     cl.Labels,
	})
	if err != nil {
		return nil, templateProblemFromErr(tmpl.Name, err)
	}
	return []byte(rendered), nil
}

// ReadConfig adapts Resolve to ConfigReader semantics for ManagedConfigService.
func (r *TemplateResolver) ReadConfig(name string) ([]byte, error) {
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, err
	}
	if resolved.Problem != nil {
		return nil, resolved.Problem
	}
	if resolved.Source == ConfigSourceNone {
		return nil, ErrClientConfigNotFound
	}
	return resolved.Bytes, nil
}

// NewTemplateCatalogue builds an immutable TemplateCatalogue from tree, hubCfg,
// and schema. Every template, group, and client entry is retained with any
// refusal attached, matching startup closed-block and validation semantics.
func NewTemplateCatalogue(tree *config.Tree, hubCfg *plugin.HubConfig, schema *config.Schema) *TemplateCatalogue {
	if hubCfg == nil && tree != nil {
		extracted, err := config.ExtractHubConfig(tree)
		if err == nil {
			hubCfg = &extracted
		}
	}
	if schema == nil {
		schema, _ = config.YANGSchema()
	}

	cat := &TemplateCatalogue{
		schema:    schema,
		templates: make(map[string]*templateEntry),
		groups:    make(map[string]*groupEntry),
		clients:   make(map[string]*clientTemplateEntry),
	}
	if hubCfg == nil {
		return cat
	}

	for _, tmpl := range hubCfg.Templates {
		cat.templateOrder = append(cat.templateOrder, tmpl.Name)
		cat.templates[tmpl.Name] = &templateEntry{
			Name:     tmpl.Name,
			Source:   tmpl.Source,
			TextHash: fleet.VersionHash([]byte(tmpl.Source)),
		}
	}
	for _, grp := range hubCfg.Groups {
		cat.groupOrder = append(cat.groupOrder, grp.Name)
		cat.groups[grp.Name] = &groupEntry{
			Name:     grp.Name,
			Template: grp.Template,
		}
	}
	for _, srv := range hubCfg.Servers {
		for clientName := range srv.Clients {
			cl, ok := cat.clients[clientName]
			if !ok {
				cl = &clientTemplateEntry{
					Name:   clientName,
					Labels: maps.Clone(srv.ClientLabels[clientName]),
				}
				cat.clients[clientName] = cl
			} else if len(cl.Labels) == 0 && len(srv.ClientLabels[clientName]) > 0 {
				cl.Labels = maps.Clone(srv.ClientLabels[clientName])
			}
			if cl.Group == "" {
				cl.Group = srv.ClientGroups[clientName]
			}
		}
	}

	if tree != nil {
		cat.attachTreeRefusals(tree, schema)
		// Also catch missing groups that arrived after validation (e.g., via overrides).
		for _, cl := range cat.clients {
			if cl.Refusal == nil && cl.Group != "" && cat.groups[cl.Group] == nil {
				cl.Refusal = unknownGroupProblem(cl.Name, cl.Group, "set bus hub group "+cl.Group+" template <template>")
			}
		}
		return cat
	}

	cat.attachConfigRefusals(hubCfg, schema)
	return cat
}

func (c *TemplateCatalogue) attachTreeRefusals(tree *config.Tree, schema *config.Schema) {
	failures := config.ValidateHubTemplateModel(tree)
	if schema != nil {
		failures = append(failures, config.CheckTemplateSources(tree, schema)...)
	}
	for _, failure := range failures {
		attachLocatedFailure(c, failure)
	}
}

func attachLocatedFailure(c *TemplateCatalogue, failure config.TreeFailure) {
	path := failure.BlockPath
	switch {
	case strings.HasPrefix(path, "bus/hub/template["):
		key, ok := extractBracketKey(path, "bus/hub/template[")
		if ok {
			if entry := c.templates[key]; entry != nil && entry.Refusal == nil {
				entry.Refusal = templateProblemFromErr(key, failure.Err)
			}
		}
	case strings.HasPrefix(path, "bus/hub/group["):
		key, ok := extractBracketKey(path, "bus/hub/group[")
		if ok {
			if entry := c.groups[key]; entry != nil && entry.Refusal == nil {
				entry.Refusal = templateProblemFromErr(entry.Template, failure.Err)
			}
		}
	case strings.HasPrefix(path, "bus/hub/server["):
		const marker = "/client["
		idx := strings.Index(path, marker)
		if idx < 0 {
			return
		}
		clientKey, ok := extractBracketKey(path[idx:], marker)
		if ok {
			if cl := c.clients[clientKey]; cl != nil && cl.Refusal == nil {
				cl.Refusal = templateProblemFromErr("", failure.Err)
			}
		}
	}
}

func extractBracketKey(s, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return "", false
	}
	key, _, found := strings.Cut(rest, "]")
	return key, found
}

func (c *TemplateCatalogue) attachConfigRefusals(hubCfg *plugin.HubConfig, schema *config.Schema) {
	for i, tmpl := range hubCfg.Templates {
		entry := c.templates[tmpl.Name]
		if !config.ValidHubTemplateOrGroupName(tmpl.Name) {
			entry.Refusal = &TemplateProblem{
				Problem:  "invalid hub template name " + tmpl.Name,
				Template: tmpl.Name,
				Fix:      "delete bus hub template " + tmpl.Name,
			}
			continue
		}
		if i >= plugin.HubTemplatesMax {
			var pb textbuf.Buffer
			pb.Str("bus hub template ").Str(tmpl.Name).Str(" exceeds the limit of ").
				Int(plugin.HubTemplatesMax).Str(" templates")
			entry.Refusal = &TemplateProblem{
				Problem:  pb.String(),
				Template: tmpl.Name,
				Fix:      "delete bus hub template " + tmpl.Name,
			}
			continue
		}
		if schema != nil {
			if err := config.CheckTemplateSource(tmpl.Source, schema); err != nil {
				entry.Refusal = templateProblemFromErr(tmpl.Name, err)
			}
		}
	}

	for i, grp := range hubCfg.Groups {
		entry := c.groups[grp.Name]
		if !config.ValidHubTemplateOrGroupName(grp.Name) {
			entry.Refusal = &TemplateProblem{
				Problem: "invalid hub group name " + grp.Name,
				Fix:     "delete bus hub group " + grp.Name,
			}
			continue
		}
		if i >= plugin.HubGroupsMax {
			var pb textbuf.Buffer
			pb.Str("bus hub group ").Str(grp.Name).Str(" exceeds the limit of ").
				Int(plugin.HubGroupsMax).Str(" groups")
			entry.Refusal = &TemplateProblem{
				Problem: pb.String(),
				Fix:     "delete bus hub group " + grp.Name,
			}
			continue
		}
		if grp.Template != "" && c.templates[grp.Template] == nil {
			entry.Refusal = unknownTemplateProblem(grp.Name, grp.Template, "delete bus hub group "+grp.Name+" template")
		}
	}

	firstBlock := make(map[string]string)
	firstGroup := make(map[string]string)
	for _, srv := range hubCfg.Servers {
		for clientName := range srv.Clients {
			group := srv.ClientGroups[clientName]
			cl := c.clients[clientName]
			if group != "" && c.groups[group] == nil && cl.Refusal == nil {
				cl.Refusal = unknownGroupProblem(clientName, group, "delete bus hub server "+srv.Name+" client "+clientName+" group")
			}
			prevBlock, seen := firstBlock[clientName]
			if !seen {
				firstBlock[clientName] = srv.Name
				firstGroup[clientName] = group
				continue
			}
			if firstGroup[clientName] != group && cl.Refusal == nil {
				var pb textbuf.Buffer
				pb.Str("group for client ").Str(clientName).Str(" differs between hub servers ").
					Str(prevBlock).Str(" and ").Str(srv.Name)
				cl.Refusal = &TemplateProblem{
					Problem: pb.String(),
					Fix:     "set bus hub server " + srv.Name + " client " + clientName + " group " + firstGroup[clientName],
				}
			}
		}
	}
}

func templateProblemFromErr(tmplName string, err error) *TemplateProblem {
	if err == nil {
		return nil
	}
	prob := &TemplateProblem{
		Template: tmplName,
		Err:      err,
	}
	if ref, ok := errors.AsType[*config.TemplateRefusal](err); ok {
		if line, named := ref.Line(); named {
			prob.Line = line
		}
		if key, missing := ref.MissingLabel(); missing {
			prob.MissingLabel = key
		}
	}
	if opErr, ok := errors.AsType[*opererr.Error](err); ok {
		prob.Problem = opErr.Problem()
		prob.Fix = opErr.Fix()
	}
	if prob.Problem == "" {
		prob.Problem = err.Error()
	}
	return prob
}
