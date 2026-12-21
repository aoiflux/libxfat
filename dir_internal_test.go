package libxfat

import (
	"errors"
	"testing"
)

func TestGetAllocatedClustersWithoutBitmapFails(t *testing.T) {
	exfat := ExFAT{}

	_, err := exfat.AllocatedClusters()
	if !errors.Is(err, ErrAllocationBitmapNotFound) {
		t.Fatalf("AllocatedClusters() error = %v, want ErrAllocationBitmapNotFound", err)
	}
}
