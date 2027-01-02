package registration

import (
	"path/filepath"
	"testing"
	"time"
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

func TestRegistryPruneExpired(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := NewRegistry(60, "")
	r.nowFn = func() time.Time { return now }

	ttl := 60
	r.Register("8001", "sip:8001@192.168.1.199:5060", "192.168.1.199", 5060, "Dahua", &ttl)

	if dropped := r.PruneExpired(); len(dropped) != 0 {
		t.Fatalf("expected no expired registrations, got %d", len(dropped))
	}

	now = now.Add(61 * time.Second)
	if r.Get("8001") != nil {
		t.Fatal("expected expired registration to be invisible to Get")
	}
	dropped := r.PruneExpired()
	if len(dropped) != 1 || dropped[0].Username != "8001" {
		t.Fatalf("expected 8001 to be pruned, got %+v", dropped)
	}
	if dropped := r.PruneExpired(); len(dropped) != 0 {
		t.Fatalf("expected second PruneExpired to be empty, got %+v", dropped)
	}
}
