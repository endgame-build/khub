// mcp_tools.go generates the MCP tools of `khub mcp` from the command tree: a
// tool's arguments are its command's positionals and flags, and a call turns
// them back into an argument list. It names no entity type and no field; those
// come from the resolved schema.

package cli

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/mcpserve"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// mcpTool is one read command as a tool.
type mcpTool struct {
	name string
	path []string // the command words after `khub`
	spec mcpSpec
	args []mcpArg // positionals first, then flags, then the field filters
	desc string
}

type mcpArgKind int

const (
	mcpPositional mcpArgKind = iota
	mcpFlag
	mcpFields
)

// mcpArg is one tool argument and where it goes on the command line.
type mcpArg struct {
	name     string
	kind     mcpArgKind
	flag     *pflag.Flag
	list     bool
	required bool
	usage    string
	enum     []string
}

// mcpFieldsArg is the argument holding the filters `khub query` takes as
// --<field> options. They sit in an object of their own because a schema may
// declare a field with the name of an option.
const mcpFieldsArg = "fields"

// mcpTools lists the exposed commands in help order. A command is exposed only
// when mcpSpecs names it, so a new one stays off the server until it is added.
func mcpTools(root *cobra.Command) []mcpTool {
	tools := []mcpTool{}
	var walk func(cmd *cobra.Command, path []string)
	walk = func(cmd *cobra.Command, path []string) {
		if spec, ok := mcpSpecs[strings.Join(path, " ")]; ok {
			tools = append(tools, mcpToolFor(cmd, path, spec))
		}
		for _, sub := range cmd.Commands() {
			walk(sub, append(slices.Clone(path), sub.Name()))
		}
	}
	walk(root, nil)
	return tools
}

func mcpToolFor(cmd *cobra.Command, path []string, spec mcpSpec) mcpTool {
	t := mcpTool{
		name: cmd.Root().Name() + "_" + strings.Join(path, "_"),
		path: path,
		spec: spec,
		desc: spec.describe,
	}
	if t.desc == "" {
		// The usage example after the colon is a command line.
		t.desc, _, _ = strings.Cut(cmd.Short, ": "+cmd.Root().Name()+" ")
		t.desc = strings.TrimSuffix(t.desc, ".") + "."
	}
	t.args = mcpPositionals(cmd)
	for i, a := range t.args {
		t.args[i].required = a.required || slices.Contains(spec.required, a.name)
	}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "format" || f.Name == "help" || slices.Contains(spec.writes, f.Name) {
			return
		}
		t.args = append(t.args, mcpArg{
			name:  entity.FieldKey(f.Name),
			kind:  mcpFlag,
			flag:  f,
			list:  f.Value.Type() == "stringArray",
			usage: f.Usage,
			enum:  optionValues[cmd.CommandPath()+" --"+f.Name],
		})
	})
	if cmd.DisableFlagParsing { // the command takes --<field> filters
		t.args = append(t.args, mcpArg{name: mcpFieldsArg, kind: mcpFields,
			usage: "Keep entities whose frontmatter field has this value, one key per field."})
	}
	return t
}

// reArgSpec reads one positional of a Click argument spec: {ID} is required,
// [TARGET] is not, and [ID]... repeats.
var reArgSpec = regexp.MustCompile(`([\[{])(\w+)[\]}](\.\.\.)?`)

func mcpPositionals(cmd *cobra.Command) []mcpArg {
	args := []mcpArg{}
	if cmd.HasSubCommands() {
		return args // a group's spec stands for its subcommands
	}
	for _, m := range reArgSpec.FindAllStringSubmatch(cmd.Annotations[annotationArgSpec], -1) {
		args = append(args, mcpArg{
			name:     strings.ToLower(m[2]),
			kind:     mcpPositional,
			required: m[1] == "{",
			list:     m[3] != "",
		})
	}
	if pathArgs[cmd.CommandPath()] {
		args = []mcpArg{{name: "path", kind: mcpPositional, list: true, usage: "Files to judge; needs changed: true."}}
	}
	return args
}

// mcpDescribe describes the tools for one schema. When the field names would take
// the list past mcpMaxAnswer it leaves them out, as it does for a schema that does
// not load.
func mcpDescribe(tools []mcpTool, resolved *schema.ResolvedSchema) []mcpserve.Tool {
	described, size := make([]mcpserve.Tool, len(tools)), 0
	for i, t := range tools {
		described[i] = t.describe(resolved)
		size += len(described[i].Description) + mcpSize(described[i].Input) + mcpSize(described[i].Output)
		if resolved != nil && size > mcpMaxAnswer {
			return mcpDescribe(tools, nil)
		}
	}
	return described
}

func mcpSize(schema *omap.Map) int {
	text, _ := canon.EncodeCLI(schema) // a schema khub built always encodes
	return len(text)
}

// describe renders the tool for tools/list. resolved is nil when the
// workspace's schema does not load.
func (t mcpTool) describe(resolved *schema.ResolvedSchema) mcpserve.Tool {
	fields := mcpFieldNames(resolved)
	properties, required := omap.New(), []any{}
	for _, a := range t.args {
		properties.Set(a.name, a.schema(fields))
		if a.required {
			required = append(required, a.name)
		}
	}
	input := omap.New()
	input.Set("type", "object")
	input.Set("properties", properties)
	if len(required) > 0 {
		input.Set("required", required)
	}
	input.Set("additionalProperties", false)
	return mcpserve.Tool{Name: t.name, Description: t.desc, Input: input, Output: t.spec.output(fields)}
}

func (a mcpArg) schema(fields []string) *omap.Map {
	s := omap.New()
	switch {
	case a.kind == mcpFields:
		s.Set("type", "object")
		if len(fields) > 0 {
			names := omap.New()
			names.Set("enum", strList(fields))
			s.Set("propertyNames", names)
		}
		s.Set("additionalProperties", jsType("string"))
	case a.list:
		s.Set("type", "array")
		s.Set("items", jsType("string"))
	case a.flag == nil:
		s.Set("type", "string")
	default:
		a.scalar(s)
	}
	if len(a.enum) > 0 {
		s.Set("enum", strList(a.enum))
	}
	if a.usage != "" {
		s.Set("description", a.usage)
	}
	return s
}

// scalar sets the type and default of a flag that takes one value.
func (a mcpArg) scalar(s *omap.Map) {
	value := a.flag.DefValue
	switch a.flag.Value.Type() {
	case "bool":
		s.Set("type", "boolean")
	case "int":
		s.Set("type", "integer")
		if n, err := strconv.Atoi(value); err == nil && n != 0 {
			s.Set("default", n)
		}
	default:
		s.Set("type", "string")
		if value != "" {
			s.Set("default", value)
		}
	}
}

// mcpFieldNames lists every field some type declares, in declaration order.
func mcpFieldNames(resolved *schema.ResolvedSchema) []string {
	names, seen := []string{}, map[string]bool{}
	if resolved == nil {
		return names
	}
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		for _, name := range rtype.FieldNames() {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

func (t mcpTool) argNames() []string {
	names := make([]string, len(t.args))
	for i, a := range t.args {
		names[i] = a.name
	}
	return names
}

// arguments reads the object a client sent, or none.
func (t mcpTool) arguments(raw []byte) (*omap.Map, *errs.Located) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := canon.DecodeOrderedJSONStrict(raw)
	if err != nil {
		return nil, errs.InvalidArgument(t.name, "arguments", "does not parse: "+err.Error())
	}
	args, ok := v.(*omap.Map)
	if !ok && v != nil {
		return nil, errs.InvalidArgument(t.name, "arguments", "takes an object")
	}
	return args, nil
}

// argv turns a call's arguments into the command line that answers it. Every
// flag is written --name=value and every positional and field filter follows a
// bare `--`, so no value can be read as an option.
func (t mcpTool) argv(args *omap.Map) ([]string, *errs.Located) {
	if args == nil {
		args = omap.New()
	}
	for _, name := range args.Keys() {
		if !slices.ContainsFunc(t.args, func(a mcpArg) bool { return a.name == name }) {
			return nil, errs.UnknownArgument(t.name, name, t.argNames())
		}
	}
	flags := append(slices.Clone(t.path), "--format=json")
	rest := []string{}
	for _, a := range t.args {
		value := args.Value(a.name)
		if value == nil {
			if a.required {
				return nil, errs.InvalidArgument(t.name, a.name, "is required")
			}
			continue
		}
		if a.kind == mcpFields {
			filters, ok := value.(*omap.Map)
			if !ok {
				return nil, errs.InvalidArgument(t.name, a.name, "takes an object of field names and values")
			}
			for _, field := range filters.Keys() {
				text, ok := mcpText(filters.Value(field))
				if strings.ContainsRune(field+text, 0) {
					return nil, errs.InvalidArgument(t.name, a.name, mcpHoldsNUL)
				}
				if !ok || field == "" || strings.Contains(field, "=") {
					return nil, errs.InvalidArgument(t.name, a.name+"."+field, "takes one field name and one value")
				}
				rest = append(rest, "--"+field+"="+text)
			}
			continue
		}
		values := []any{value}
		if list, ok := value.([]any); ok && a.list {
			values = list
		}
		for _, v := range values {
			text, ok := mcpText(v)
			switch {
			case !ok && a.list:
				return nil, errs.InvalidArgument(t.name, a.name, "takes a list of strings")
			case !ok:
				return nil, errs.InvalidArgument(t.name, a.name, "takes one value")
			case strings.ContainsRune(text, 0):
				return nil, errs.InvalidArgument(t.name, a.name, mcpHoldsNUL)
			case !a.reads(text):
				return nil, errs.InvalidArgument(t.name, a.name, "takes "+mcpKinds[a.flag.Value.Type()])
			case a.kind == mcpFlag:
				flags = append(flags, "--"+a.flag.Name+"="+text)
			default:
				rest = append(rest, text)
			}
		}
	}
	if len(rest) > 0 {
		flags = append(append(flags, "--"), rest...)
	}
	return flags, nil
}

// mcpHoldsNUL refuses text that no command line can carry.
const mcpHoldsNUL = "holds a NUL character"

// mcpKinds names what an option that is not text takes.
var mcpKinds = map[string]string{"int": "a whole number", "bool": "true or false"}

// reads reports whether the command would read text as the argument's type.
func (a mcpArg) reads(text string) bool {
	if a.flag == nil {
		return true
	}
	var err error
	switch a.flag.Value.Type() {
	case "int":
		_, err = strconv.ParseInt(text, 0, 64)
	case "bool":
		_, err = strconv.ParseBool(text)
	}
	return err == nil
}

// mcpText spells a scalar as the command line takes it. A whole number a client
// sends as 3.0 is 3, since JSON has one number type.
func mcpText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case canon.BigInt:
		return x.Literal, true
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return fmt.Sprintf("%.0f", x), true
		}
		return canon.PyFloatRepr(x), true
	}
	return "", false
}
