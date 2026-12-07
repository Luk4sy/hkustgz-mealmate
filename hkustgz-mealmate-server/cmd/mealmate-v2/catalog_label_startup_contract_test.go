package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func TestPhase1LabelsStartupRejectsNoncanonicalSpiceWithCustomCollation(t *testing.T) {
	setup := strings.Replace(phase1LabelDDL, "spice_level TEXT CHECK", "spice_level TEXT COLLATE RTRIM CHECK", 1) + `
INSERT INTO food_menu_labels (food_id, spice_level, workbook_sha256, annotation_row)
VALUES ('f1', '辣 ', printf('%064d',0), 2);
`
	checkPhase1R5StartupRejection(t, setup, false, "food_menu_labels")
}

func TestPhase1LabelsStartupIgnoresUnrelatedSameNamedTrigger(t *testing.T) {
	const trigger = `
CREATE TRIGGER food_menu_labels AFTER UPDATE ON food BEGIN SELECT 1; END;
`
	for _, tc := range []struct {
		name, setup, wantStatus string
	}{
		{"legacy", trigger, "unknown"},
		{"labeled", trigger + phase1LabelDDL + `
INSERT INTO food_menu_labels (food_id, spice_level, workbook_sha256, annotation_row)
VALUES ('f1', '辣', printf('%064d',0), 2);
`, "recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.sqlite")
			createBootstrapCatalog(t, path, tc.setup)
			db, err := catalog.OpenReadOnly(t.Context(), path, bootstrapSHA(t, path))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			labels, err := catalog.ReadMenuLabels(t.Context(), db, []string{"f1"})
			if err != nil {
				t.Fatal(err)
			}
			if got := labels["f1"].SpiceLevel.Status; got != tc.wantStatus {
				t.Fatalf("spice status = %q, want %q", got, tc.wantStatus)
			}
		})
	}
}
