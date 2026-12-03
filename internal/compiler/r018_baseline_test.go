package compiler

import "testing"

func TestR018LegacyLargeIRGolden(t *testing.T) {
	p, ds := Compile(source(t, marshalApplication(t, toolDocumentForSizeTest(t))), toolCompilerCatalog(testToolCatalog(t)))
	if !p.Valid() {
		t.Fatal(ds)
	}
	const golden = "3f86ac2be777db9062e972bd920e20a11fd915bebeab5929a0fd3c6b34caf803"
	if p.Hash() != golden {
		t.Fatalf("legacy 1.6.0 IR changed: %s", p.Hash())
	}
}
