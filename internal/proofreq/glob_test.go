package proofreq

import "testing"

func TestGlobSemantics(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"apps/console/**", "apps/console/src/page.tsx", true},
		{"apps/console/**", "apps/console/a.tsx", true},
		{"apps/console/**", "apps/consolex/a.tsx", false},
		{"apps/console/**", "x/apps/console/a.tsx", false},
		// Patterns are anchored at the repository root.
		{"*.tsx", "page.tsx", true},
		{"*.tsx", "src/page.tsx", false},
		{"**/*.tsx", "page.tsx", true},
		{"**/*.tsx", "a/b/c/page.tsx", true},
		{"**/*.tsx", "a/b/c/page.ts", false},
		// A single star never crosses a slash.
		{"src/*/page.tsx", "src/a/page.tsx", true},
		{"src/*/page.tsx", "src/a/b/page.tsx", false},
		{"src/**/page.tsx", "src/page.tsx", true},
		{"src/**/page.tsx", "src/a/b/page.tsx", true},
		{"**/models/**/*.tla", "specs/models/queue/claim.tla", true},
		{"**/models/**/*.tla", "specs/model/claim.tla", false},
		{"a/**/**/b", "a/b", true},
		{"src/?.ts", "src/a.ts", true},
		{"src/[ab].ts", "src/c.ts", false},
		// Matching is case-sensitive, like git paths.
		{"Apps/**", "apps/x.ts", false},
	}
	for _, c := range cases {
		g, err := compileGlob(c.pattern)
		if err != nil {
			t.Fatalf("compileGlob(%q) error = %v", c.pattern, err)
		}
		if got := g.match(c.name); got != c.want {
			t.Errorf("%q matches %q = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestGlobWithManyDoubleStarsStaysFast(t *testing.T) {
	g, err := compileGlob("**/a/**/a/**/a/**/a/**/a/**/b")
	if err != nil {
		t.Fatal(err)
	}
	name := ""
	for range 200 {
		name += "a/"
	}
	if g.match(name + "c") {
		t.Error("matched a path that ends in c")
	}
}
