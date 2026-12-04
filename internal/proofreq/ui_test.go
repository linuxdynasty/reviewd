package proofreq

import (
	"slices"
	"testing"
)

func TestFrontendComponentsAndPagesOweUIRuntimeProof(t *testing.T) {
	for _, f := range []string{
		"apps/console/src/Dashboard.tsx",
		"web/src/App.jsx",
		"ui/src/components/Button.vue",
		"site/src/routes/+page.svelte",
		"site/src/pages/index.astro",
		"web/src/styles/theme.css",
		"web/src/styles/theme.scss",
		"web/src/components/button.ts",
		"web/src/pages/home.js",
		"web/templates/views/index.html",
	} {
		got := ids([]string{f})
		if !slices.Contains(got, "ui-runtime") {
			t.Errorf("%s: requirements = %v, want ui-runtime", f, got)
		}
	}
}

func TestNonUIAndTestFilesDoNotOweUIRuntimeProof(t *testing.T) {
	for _, f := range []string{
		"internal/app/app.go",
		"web/src/api/client.ts",
		"web/src/components/Button.test.tsx",
		"web/src/__tests__/App.tsx",
		"docs/ui.md",
		"tests/e2e/login.spec.ts",
	} {
		if got := ids([]string{f}); slices.Contains(got, "ui-runtime") {
			t.Errorf("%s: requirements = %v, want no ui-runtime", f, got)
		}
	}
}

func TestUIRuntimeMatchesE2EPlaywrightAndAccessibilityChecks(t *testing.T) {
	r, ok := ByID("ui-runtime")
	if !ok {
		t.Fatal("no ui-runtime requirement")
	}
	for _, want := range []string{"e2e", "playwright", "a11y", "accessibility"} {
		if !slices.Contains(r.CheckPatterns, want) {
			t.Errorf("ui-runtime check patterns = %v, missing %q", r.CheckPatterns, want)
		}
	}
	if !slices.Contains(r.Artifacts, "screenshot") {
		t.Errorf("ui-runtime artifacts = %v, want screenshot", r.Artifacts)
	}
}

func TestArtifactKindsHaveKeywords(t *testing.T) {
	for _, k := range ArtifactKinds() {
		if len(ArtifactKeywords(k)) == 0 || ArtifactDescription(k) == "" {
			t.Errorf("artifact %q has no keywords or description", k)
		}
	}
	if !slices.Equal(ArtifactKinds(), []string{"measurement", "screenshot", "snapshot", "statechart"}) {
		t.Errorf("artifact kinds = %v", ArtifactKinds())
	}
}
