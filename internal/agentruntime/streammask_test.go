package agentruntime

import (
	"strings"
	"testing"
)

func TestStreamMaskerMasksSecretSplitAcrossChunks(t *testing.T) {
	sm := newStreamMasker(newMasker([]string{"s3cr3t-value"}))
	out := sm.Write("stdout", []byte("prefix s3cr"))
	out += sm.Write("stdout", []byte("3t-value suffix"))
	out += sm.Flush("stdout")
	if strings.Contains(out, "s3cr3t-value") {
		t.Fatalf("secret split across chunks leaked: %q", out)
	}
	if !strings.Contains(out, "***") || !strings.Contains(out, "suffix") {
		t.Fatalf("expected masked secret and surrounding text, got %q", out)
	}
}
