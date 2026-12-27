package printing

import (
	"testing"
)

func TestPrintCatalogueIsStandardBWOnly(t *testing.T) {
	if len(PrintOptions) != 4 {
		t.Fatal("expected four print choices")
	}
	for _, id := range []string{"standard-matte", "standard-gloss", "hardcover-matte", "hardcover-gloss"} {
		if _, err := SelectedPrintOption(id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"premium-matte", "color-gloss"} {
		if _, err := SelectedPrintOption(id); err == nil {
			t.Fatal("removed print choice still offered")
		}
	}
}
