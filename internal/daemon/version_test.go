package daemon

import (
	"strings"
	"testing"
)

func TestCheckVersionUpgrade(t *testing.T) {
	if mismatch, _ := CheckVersionUpgrade("0.2.0", "abc1234", "deadbeef00112233", "0.2.0", "abc1234", "deadbeef00112233"); mismatch {
		t.Fatal("identical version/build/hash must not report mismatch")
	}
	if mismatch, hint := CheckVersionUpgrade("0.2.0", "abc1234", "aaaa", "0.3.0", "def5678", "bbbb"); !mismatch || !strings.Contains(hint, "dodo mux restart") {
		t.Fatalf("expected mismatch hint on version change, got mismatch=%v hint=%q", mismatch, hint)
	}
	if mismatch, hint := CheckVersionUpgrade("0.2.0", "dev", "1111222233334444", "0.2.0", "dev", "5555666677778888"); !mismatch || !strings.Contains(hint, "11112222") {
		t.Fatalf("expected mismatch hint on binary hash change, got mismatch=%v hint=%q", mismatch, hint)
	}
}
