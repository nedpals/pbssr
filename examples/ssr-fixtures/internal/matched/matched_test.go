package matched

import (
	"testing"
)

func TestPageCasesAndExpectedPayload(t *testing.T) {
	limit20, ok := FindPageCase("limit-20")
	if !ok {
		t.Fatal("missing limit-20 case")
	}
	payload := ExpectedPayload(limit20, "ascii")
	if payload.Total != 1000 || len(payload.Items) != 20 {
		t.Fatalf("limit-20 payload total=%d items=%d, want total=1000 items=20", payload.Total, len(payload.Items))
	}
	full := APIPayload(limit20, "ascii")
	if full.Total != 1000 || len(full.Items) != 1000 {
		t.Fatalf("limit-20 API payload total=%d items=%d, want total=1000 items=1000", full.Total, len(full.Items))
	}
	genuine100, ok := FindPageCase("genuine-100")
	if !ok {
		t.Fatal("missing genuine-100 case")
	}
	genuine := ExpectedPayload(genuine100, "escape")
	if genuine.Total != 100 || len(genuine.Items) != 100 {
		t.Fatalf("genuine-100 escape payload total=%d items=%d", genuine.Total, len(genuine.Items))
	}
}

func TestQuery(t *testing.T) {
	page, _ := FindPageCase("limit-20")
	if got := Query("react", page, "escape"); got != "charset=escape&items=1000&limit=20&renderer=react" {
		t.Fatalf("Query = %q", got)
	}
	if got := Query("plain", page, "ascii"); got != "items=1000&limit=20&renderer=plain" {
		t.Fatalf("Query ascii = %q", got)
	}
	if got := QueryWithBootstrap("plain", page, "ascii", "raw"); got != "bootstrap=raw&items=1000&limit=20&renderer=plain" {
		t.Fatalf("QueryWithBootstrap = %q", got)
	}
}

func TestBootstrapModes(t *testing.T) {
	if len(BootstrapModeVariants) != 7 {
		t.Fatalf("BootstrapModeVariants = %d, want 7", len(BootstrapModeVariants))
	}
	for _, variant := range BootstrapModeVariants {
		if variant.Name == "plain-fast" || variant.Name == "stream" {
			t.Fatalf("unexpected bootstrap mode variant %q", variant.Name)
		}
	}
	modes, err := ParseBootstrapModeList("all")
	if err != nil || len(modes) != 4 {
		t.Fatalf("ParseBootstrapModeList(all) = %v, %v", modes, err)
	}
	modes, err = ParseBootstrapModeList("combined, raw,combined")
	if err != nil || len(modes) != 2 || modes[0] != "combined" || modes[1] != "raw" {
		t.Fatalf("ParseBootstrapModeList(list) = %v, %v", modes, err)
	}
	if _, err := ParseBootstrapModeList("fast"); err == nil {
		t.Fatal("ParseBootstrapModeList accepted unknown mode")
	}
}
