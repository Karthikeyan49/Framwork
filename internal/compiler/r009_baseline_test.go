package compiler

import (
	"os"
	"testing"
)

func TestR009LegacyToolIRGolden(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/examples/workflow-tool-draft-v1.5.json")
	if err != nil {
		t.Fatal(err)
	}
	p, ds := Compile(source(t, raw), toolCompilerCatalog(testToolCatalog(t)))
	if !p.Valid() {
		t.Fatal(ds)
	}
	const golden = "925cc14039ec24f14e2c201b285645f260bf6491bae01f90ef43392a00f98155"
	if p.Hash() != golden {
		t.Fatalf("legacy tool IR changed: %s", p.Hash())
	}
}
