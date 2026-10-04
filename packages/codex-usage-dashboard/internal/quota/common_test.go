package quota

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestCommonQuotaUsesOnlyConfiguredDatasetMetadata(t *testing.T) {
	cfg := testConfig()
	cfg.CommonDataset = "tank/common"
	called := false
	snapshot := collectCommon(context.Background(), cfg, func(ctx context.Context, binary, dataset string, properties []string, uid *uint32) (map[string]string, error) {
		called = true
		if binary != cfg.ZFSBin || dataset != cfg.CommonDataset || uid != nil || !reflect.DeepEqual(properties, []string{"referenced", "used", "refquota", "quota", "available"}) {
			t.Fatal("common query escaped fixed dataset metadata")
		}
		return map[string]string{"referenced": "40", "used": "60", "refquota": "0", "quota": "0", "available": "100"}, nil
	})
	if !called || snapshot.Validate() != nil || snapshot.Scope != "common" || *snapshot.Roots[0].UsedBytes != 60 || snapshot.Roots[0].QuotaBytes != nil || *snapshot.Roots[0].AvailableBytes != 100 {
		t.Fatalf("invalid common quota: %+v", snapshot)
	}
	snapshot = collectCommon(context.Background(), cfg, func(context.Context, string, string, []string, *uint32) (map[string]string, error) {
		return nil, errors.New("unavailable")
	})
	if snapshot.Validate() != nil || snapshot.Roots[0].State != "unavailable" || snapshot.Roots[0].UsedBytes != nil {
		t.Fatal("missing common quota became zero")
	}
	cfg.CommonDataset = "tank/common@snap"
	if cfg.validate() == nil {
		t.Fatal("snapshot common dataset accepted")
	}
}
