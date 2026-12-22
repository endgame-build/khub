package extract

// What a `khub add` call can carry. The envelope is JSON and the capture is a
// command line, so some JSON values have no spelling there or are stored as
// something else: a comma splits a list item in two, a list under an
// undeclared key becomes one string. Conform refuses those, because the
// record it passed would not be the record add writes.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// optionSet is addOptions as a lookup, each name as the command line spells it.
func optionSet(addOptions []string) map[string]bool {
	set := map[string]bool{}
	for _, name := range addOptions {
		set[name] = true
	}
	return set
}

// optionName is the field or relation `--<key>=<value>` sets on add, or why no
// add call can set the one key names: the option is add's own, the type
// declares the name with a '-', which add reads as '_', or another key, in
// spelled, already sets it.
func (c *conformer) optionName(rtype *schema.ResolvedType, key string, spelled map[string]string) (name, reason string) {
	name = entity.FieldKey(key)
	first, taken := spelled[name]
	spelled[name] = key
	switch {
	case strings.Contains(key, "="):
		reason = "`khub add` ends an option's name at '='; spell the key without one"
	case holdsNUL(key):
		reason = nulReason
	case c.options[key]:
		reason = fmt.Sprintf("'%s' is an option of `khub add`, so no call can set a field of that name; leave it out", key)
	case unreachable(rtype, key):
		reason = fmt.Sprintf("`khub add` reads '%s' as '%s', so no call can set the declared '%s'; leave it out",
			key, name, key)
	case taken:
		reason = fmt.Sprintf("'%s' and '%s' both set '%s' on `khub add`; give one of them", first, key, name)
	}
	return name, reason
}

// unreachable reports whether the type declares name with a '-', which add
// reads as '_', so no option sets it.
func unreachable(rtype *schema.ResolvedType, name string) bool {
	return rtype.Declares(name) && entity.FieldKey(name) != name
}

// nulReason is why no add call carries a NUL: the system ends an argument there.
const nulReason = "holds a NUL character, which no command line can carry; write it without one"

// holdsNUL reports a NUL in a string or in an item of a list.
func holdsNUL(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.ContainsRune(v, 0)
	case []any:
		return slices.ContainsFunc(v, holdsNUL)
	}
	return false
}

// carried is value as add stores it under the declared attribute attr, or the
// reason no add call can carry it. A blank value is null, as partition stores
// it: absent, so a required one is a gap.
func carried(attr *schema.ResolvedAttribute, value any) (stored any, reason string) {
	isList := attr.BaseType == "list"
	if text, isText := value.(string); value == nil || isText && strings.TrimSpace(text) == "" {
		return nil, ""
	}
	if attr.HoldsObjects() {
		return nil, errs.ValueShape("", attr.Name, isList).Message
	}
	switch v := value.(type) {
	case string:
		if isList { // one string is the text of the option, commas and all
			var items []any
			for _, part := range strings.Split(v, ",") {
				items = append(items, part)
			}
			return carriedList(attr.Name, items)
		}
	case []any:
		if !isList {
			return nil, fmt.Sprintf("%s takes one value, not a list", attr.Name)
		}
		return carriedList(attr.Name, v)
	case *omap.Map:
		return nil, fmt.Sprintf("%s takes no object", attr.Name)
	}
	return value, ""
}

// carriedList is items as add stores them: trimmed, and split on every comma,
// so an item holding one would land as two.
func carriedList(name string, items []any) (any, string) {
	out := make([]any, len(items))
	for i, item := range items {
		switch v := item.(type) {
		case nil, []any, *omap.Map:
			return nil, fmt.Sprintf("%s[%d] must be a string, a number or a bool", name, i)
		case string:
			text := strings.TrimSpace(v)
			if text == "" {
				return nil, fmt.Sprintf("%s[%d] is blank; leave it out", name, i)
			}
			if strings.Contains(text, ",") {
				return nil, fmt.Sprintf("%s[%d] '%s' holds a comma, and `khub add` splits a list on commas; "+
					"write the item without one", name, i, text)
			}
			out[i] = text
		default:
			out[i] = v
		}
	}
	return out, ""
}

// undeclaredReason is why add cannot carry value under a key the type does not
// declare, "" when it can. add stores such a key as text.
func undeclaredReason(key string, value any) string {
	switch value.(type) {
	case []any, *omap.Map:
		return fmt.Sprintf("the type declares no field '%s', and `khub add` stores an undeclared one as text; "+
			"give one string, number or bool, or leave it out", key)
	}
	return ""
}
