package extract

// What a `khub add` call can carry. The envelope is JSON and the capture is a
// command line, so some JSON values have no spelling there or are stored as
// something else: a comma splits a list item in two, a list under an
// undeclared key becomes one string. Conform refuses those, because the
// record it passed would not be the record add writes.

import (
	"fmt"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// carried is value as add stores it under the declared attribute attr, or the
// reason no add call can carry it. A blank value is null, as partition stores
// it: absent, so a required one is a gap.
func carried(attr *schema.ResolvedAttribute, value any) (stored any, reason string) {
	isList := attr.BaseType == "list"
	if attr.HoldsObjects() {
		return nil, errs.ValueShape("", attr.Name, isList).Message
	}
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, ""
		}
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
