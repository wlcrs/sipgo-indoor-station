package registration

import (
	"path/filepath"
	"testing"
)

func TestRegistryPersistence(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "regs.json")
	r1 := NewRegistry(3600, storePath)
	ttl := 120
	if reg := r1.Register("8001", "sip:8001@192.168.1.199:5060", "192.168.1.199", 5060, "Dahua", &ttl); reg == nil {
		t.Fatal("expected registration to be stored")
	}

	r2 := NewRegistry(3600, storePath)
	got := r2.Get("8001")
	if got == nil {
		t.Fatal("expected registration to be restored from disk")
	}
	if got.SourceIP != "192.168.1.199" || got.SourcePort != 5060 {
		t.Fatalf("unexpected source: %+v", got)
	}

	zero := 0
	if reg := r2.Register("8001", "sip:8001@192.168.1.199:5060", "192.168.1.199", 5060, "Dahua", &zero); reg != nil {
		t.Fatal("expected expires=0 to unregister")
	}
	if r2.Get("8001") != nil {
		t.Fatal("expected 8001 to be removed")
	}
}
