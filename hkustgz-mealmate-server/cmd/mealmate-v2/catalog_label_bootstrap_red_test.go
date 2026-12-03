package main

import (
	"path/filepath"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestPhase1LabelsREDMalformedCatalogStartup(t *testing.T) {
	// With the original Catalog tables intact and the real file SHA, a
	// malformed optional label object must fail before Runtime is opened.
	for _, tc := range []struct {
		name  string
		setup string
	}{
		{
			name: "spicy_level_instead_of_spice_level",
			setup: strings.ReplaceAll(
				strings.Replace(phase1LabelDDL, "    spice_level TEXT", "    spicy_level TEXT", 1),
				"CHECK (spice_level IN", "CHECK (spicy_level IN"),
		},
		{
			name: "view_instead_of_table",
			setup: phase1LabelDDL + `
ALTER TABLE food_menu_labels RENAME TO label_backing;
CREATE VIEW food_menu_labels AS SELECT * FROM label_backing;
`,
		},
		{
			name: "nonunique_food_id",
			setup: strings.Replace(phase1LabelDDL, " PRIMARY KEY", "", 1) + `
INSERT INTO food_menu_labels (food_id, spice_level, workbook_sha256, annotation_row)
VALUES ('f1', '不辣', printf('%064d',0), 2), ('f1', '辣', printf('%064d',0), 3);
`,
		},
		{
			name:  "food_id_without_unique_constraint",
			setup: strings.Replace(phase1LabelDDL, " PRIMARY KEY", "", 1),
		},
		{
			name: "invalid_spice_enum",
			setup: strings.Replace(phase1LabelDDL, " CHECK (spice_level IN ('辣', '不辣', '未知', '不适用'))", "", 1) + `
INSERT INTO food_menu_labels (food_id, spice_level, workbook_sha256, annotation_row)
VALUES ('f1', '微辣', printf('%064d',0), 2);
`,
		},
		{
			name:  "missing_ingredients_column",
			setup: strings.Replace(phase1LabelDDL, "    ingredients TEXT,\n", "", 1),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkPhase1R5StartupRejection(t, tc.setup, false, "food_menu_labels")
		})
	}
}

func TestPhase1LabelsStartupWrongSHAControl(t *testing.T) {
	checkPhase1R5StartupRejection(t, phase1LabelDDL, true, "SHA-256 mismatch")
}

func checkPhase1R5StartupRejection(t *testing.T, setup string, wrongSHA bool, want string) {
	t.Helper()
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	poolTemp := t.TempDir()
	t.Setenv("TMPDIR", poolTemp)
	catalogPath := filepath.Join(t.TempDir(), "catalog.sqlite")
	runtimePath := filepath.Join(t.TempDir(), "runtime.sqlite")
	createBootstrapCatalog(t, catalogPath, setup)
	catalogSHA := bootstrapSHA(t, catalogPath)
	flagSHA := catalogSHA
	if wrongSHA {
		legacyPath := filepath.Join(t.TempDir(), "legacy.sqlite")
		createBootstrapCatalog(t, legacyPath, "")
		flagSHA = bootstrapSHA(t, legacyPath)
		if flagSHA == catalogSHA {
			t.Fatal("fixture must supply the old Catalog SHA with the labeled file")
		}
	}
	args := appendCatalogArgs([]string{
		"-catalog-agent", "-db", runtimePath, "-listen", "127.0.0.1:0",
		"-provider", "http://127.0.0.1:1/v1",
	}, catalogPath, flagSHA)
	providerStarts := 0
	service, err := openDevelopmentService(t.Context(), args, func(name, baseURL string) model.Model {
		providerStarts++
		return bootstrapTestProvider(name, baseURL)
	})
	if service != nil {
		if err := service.close(); err != nil {
			t.Error(err)
		}
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Catalog startup error = %v; want rejection identifying %q", err, want)
	}
	if providerStarts != 0 {
		t.Errorf("provider constructed %d time(s) for an invalid Catalog", providerStarts)
	}
	assertBootstrapMissing(t, runtimePath)
	assertBootstrapMissing(t, runtimePath+".lock")
	assertBootstrapTempEmpty(t, poolTemp)
	if got := bootstrapSHA(t, catalogPath); got != catalogSHA {
		t.Error("startup changed the fixture Catalog")
	}
}
