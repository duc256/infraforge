package contracts

import (
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
)

// The contract is shared byte-for-byte with other tools. Changing one of these
// files needs coordination and a contract version decision, not a new hash here.
func TestContractFilesAreUnchanged(t *testing.T) {
	for path, want := range map[string]string{
		"SEMANTICS.md":                      "72aa833b497c6a1e7eda4cf1b707d75d3bf979709c0d8ae7c4828801cde947a2",
		"experiment.schema.json":            "e7b3b87e49e1ed166d2115ff2d1852c938746c26b8b6fe6eb24bd635bd5d9ae4",
		"result.schema.json":                "e6505d3258d2d26559d2e8052e56a6210c6965f92eefbffcfc52db762253f6ee",
		"fixtures/invalid-cache.json":       "63405fdce8cbbf92d84e022377f3db2d3eaa7bfc47f67eafbbc0b5565ce1d129",
		"fixtures/invalid-pool-budget.json": "a8e64ce1f3e041fc4d3f0b3938647295d3f23d2d5f580609712b6c4f2782e618",
		"fixtures/invalid-version.json":     "563cdf451f9ac645a2307e33fde56e26bafc113d58c52312bf2bee4f07aef712",
		"fixtures/synthetic-result.json":    "99181b5d87b91a2680595a0579c61249765fc1f03ee16eab639a73c4d54b6653",
		"fixtures/workload-vectors.json":    "c6e6d737ebd12002b292905cd00019e440013ab297c5de999f426ba874b66225",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
			t.Errorf("%s changed: SHA-256 %s, want %s", path, got, want)
		}
	}
}
