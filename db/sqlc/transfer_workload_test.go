package db

import (
	"testing"
)

func TestTransferTxDeadlock(t *testing.T) {
	runTransferWorkload(t, "reciprocal", 100, 10, 20_000)
}

func TestTransferWorkloads(t *testing.T) {
	for _, scenario := range []string{"sufficient", "insufficient", "reciprocal"} {
		t.Run(scenario, func(t *testing.T) {
			funding := int64(20_000)
			if scenario == "insufficient" {
				funding = 5_000
			}
			runTransferWorkload(t, scenario, 100, 10, funding)
		})
	}
}
