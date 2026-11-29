package ossie

import (
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		expr string
		want Rule
	}{
		{`"use-case".title`, Rule{Kind: Presence, Subject: Name{"use-case", true}, Member: Name{"title", false}}},
		{`invoice.title`, Rule{Kind: Presence, Subject: Name{"invoice", false}, Member: Name{"title", false}}},
		{`"use-case"."served_by"`, Rule{Kind: Presence, Subject: Name{"use-case", true}, Member: Name{"served_by", true}}},
		{`Trigger IN ('human', 'scheduled')`, Rule{Kind: InList, Subject: Name{"Trigger", false}, Values: []string{"human", "scheduled"}}},
		{`trigger in ('it''s')`, Rule{Kind: InList, Subject: Name{"trigger", false}, Values: []string{"it's"}}},
		{`REGEXP_LIKE(Slug, '^[a-z]+$')`, Rule{Kind: RegexpLike, Subject: Name{"Slug", false}, Pattern: `^[a-z]+$`}},
		{`regexp_like ( "My Slug" , '\d{4}' )`, Rule{Kind: RegexpLike, Subject: Name{"My Slug", true}, Pattern: `\d{4}`}},

		{`invoice.paid_at >= invoice.issued_at`, Rule{}},
		{`Trigger NOT IN ('a')`, Rule{}},
		{`Trigger IN (1, 2)`, Rule{}},
		{`Trigger IN ()`, Rule{}},
		{`a.b.c`, Rule{}},
		{`title`, Rule{}},
		{`REGEXP_LIKE(Slug, 'a', 'i')`, Rule{}},
		{`"unterminated`, Rule{}},
		{`Trigger IN ('a') AND x.y`, Rule{}},
		{``, Rule{}},
	}
	for _, tc := range cases {
		if got := Classify(tc.expr); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Classify(%q) = %+v, want %+v", tc.expr, got, tc.want)
		}
	}
}

func TestNameIs(t *testing.T) {
	if !(Name{"Trigger", false}).Is("trigger") {
		t.Error("a regular identifier matches without regard to case")
	}
	if (Name{"Trigger", true}).Is("trigger") {
		t.Error("a quoted identifier matches exactly")
	}
	if !(Name{"use-case", true}).Is("use-case") {
		t.Error("a quoted identifier matches its own text")
	}
}

// TestIdentRoundTrips holds every written name reading back as itself.
func TestIdentRoundTrips(t *testing.T) {
	for _, name := range []string{"title", "use-case", "Trigger", "order", "date", "my slug", `a"b`, "served_by", "x$1", "1st", ""} {
		for _, exact := range []bool{false, true} {
			rule := Classify(Ident(name, exact) + "." + Ident("member", false))
			if rule.Kind != Presence || !rule.Subject.Is(name) || (exact && !rule.Subject.Quoted) {
				t.Errorf("Ident(%q, %v) = %s reads back as %+v", name, exact, Ident(name, exact), rule)
			}
		}
	}
	if got := Ident("title", false); got != "title" {
		t.Errorf("a regular identifier is written bare, got %s", got)
	}
	if got := Ident("order", false); got != `"order"` {
		t.Errorf("a keyword is written quoted, got %s", got)
	}
	rule := Classify("X IN (" + Str("it's") + ", " + Str("") + ")")
	if rule.Kind != InList || !reflect.DeepEqual(rule.Values, []string{"it's", ""}) {
		t.Errorf("Str does not read back: %+v", rule)
	}
}
