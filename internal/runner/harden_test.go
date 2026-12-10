package runner

import "testing"

func TestSandboxUIDFor(t *testing.T) {
	if got := SandboxUIDFor(""); got != SandboxUID {
		t.Fatalf("empty id: got %d, want %d", got, SandboxUID)
	}
	for _, id := range []string{"a", "job-1", "job-2", "oasjob0123456789abcdef", "x/y z", "é"} {
		got := SandboxUIDFor(id)
		if got < 20000 || got >= 60000 {
			t.Errorf("SandboxUIDFor(%q) = %d, outside [20000, 60000)", id, got)
		}
		if again := SandboxUIDFor(id); again != got {
			t.Errorf("SandboxUIDFor(%q) not stable: %d then %d", id, got, again)
		}
	}
	if SandboxUIDFor(SelfCheckJobID) == SandboxUID {
		t.Error("the self-check would not exercise a per-job uid")
	}
	if SandboxUIDFor("job-1") == SandboxUIDFor("job-2") {
		t.Error("two different ids map to the same uid")
	}
}
