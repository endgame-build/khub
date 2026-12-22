package ossie

import "strings"

// keywords are the words the Ossie expression grammar gives a meaning, so a
// name spelled like one is written quoted.
var keywords = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`AND AS ASC BETWEEN BY CASE CAST CURRENT CURRENT_DATE CURRENT_TIME
		CURRENT_TIMESTAMP DATE DESC DISTINCT ELSE END EXTRACT FALSE FILTER FIRST FOLLOWING FROM GROUP
		ILIKE IN IS LAST LIKE NOT NULL NULLS OR ORDER OVER PARTITION POSITION PRECEDING RANGE ROW ROWS
		THEN TIME TIMESTAMP TIMESTAMP_NTZ TRUE TRY_CAST UNBOUNDED WHEN WHERE WITHIN`) {
		keywords[w] = true
	}
}

// Ident writes name as an identifier of an expression. A regular identifier is
// case-insensitive, so a name is quoted when exact is set, as it must be once
// another name differs from it only by case. A name that is no regular
// identifier, or is spelled like a keyword, is always quoted.
func Ident(name string, exact bool) string {
	if !exact && regular(name) && !keywords[strings.ToUpper(name)] {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func regular(name string) bool {
	if name == "" || !identStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !identPart(name[i]) {
			return false
		}
	}
	return true
}

// Str writes s as a string literal.
func Str(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
