package controlplane

import (
	"fmt"
	"testing"

	"github.com/dymmer-code/dymploy/internal/queue"
)

func TestARefusedAbortSaysThatThePointOfNoReturnIsPast(t *testing.T) {
	if got := errorCode(fmt.Errorf("aborting: %w", queue.ErrCommitted)); got != "point_of_no_return" {
		t.Fatalf("code: %q", got)
	}
	if got := errorCode(fmt.Errorf("boom")); got != "unavailable" {
		t.Fatalf("code: %q", got)
	}
}
