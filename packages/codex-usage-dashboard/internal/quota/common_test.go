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
		if binary != cfg.ZFSBin || dataset != cfg.CommonDataset || uid != nil || !reflect.DeepEqual(properties,
			[]string{"referenced", "used", "refquota", "quota", "available", "usedbydataset", "usedbysnapshots", "usedbychildren", "usedbyrefreservation"}) {
			t.Fatal("common query escaped fixed dataset metadata")
		}
		return commonProperties(), nil
	})
	if !called || snapshot.Validate() != nil || snapshot.Scope != "common" || *snapshot.Roots[0].UsedBytes != 60 || snapshot.Roots[0].QuotaBytes != nil || *snapshot.Roots[0].AvailableBytes != 100 {
		t.Fatalf("invalid common quota: %+v", snapshot)
	}
	root := snapshot.Roots[0]
	if root.DatasetBytes == nil || *root.DatasetBytes != 40 || root.SnapshotBytes == nil || *root.SnapshotBytes != 12 ||
		root.ChildDatasetBytes == nil || *root.ChildDatasetBytes != 5 || root.ReservationBytes == nil || *root.ReservationBytes != 3 {
		t.Fatalf("common live/snapshot components missing: %+v", root)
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

func commonProperties() map[string]string {
	return map[string]string{
		"referenced": "40", "used": "60", "refquota": "0", "quota": "0", "available": "100",
		"usedbydataset": "40", "usedbysnapshots": "12", "usedbychildren": "5", "usedbyrefreservation": "3",
	}
}

func TestCommonQuotaUsesTotalAcrossQuotaKinds(t *testing.T) {
	cfg := testConfig()
	cfg.CommonDataset = "tank/common"
	for _, kind := range []string{"refquota", "quota"} {
		t.Run(kind, func(t *testing.T) {
			snapshot := collectCommon(context.Background(), cfg, func(context.Context, string, string, []string, *uint32) (map[string]string, error) {
				properties := commonProperties()
				properties[kind] = "200"
				return properties, nil
			})
			root := snapshot.Roots[0]
			if err := snapshot.Validate(); err != nil || root.State != "ok" || root.QuotaKind != kind || *root.UsedBytes != 60 || *root.DatasetBytes != 40 {
				t.Fatalf("common total replaced with live referenced usage: %+v, %v", root, err)
			}
		})
	}
}

func TestCommonMissingInvalidComponentsAreUnavailableNeverZero(t *testing.T) {
	cfg := testConfig()
	cfg.CommonDataset = "tank/common"
	for _, property := range []string{"usedbydataset", "usedbysnapshots", "usedbychildren", "usedbyrefreservation"} {
		for _, value := range []string{"missing", "-1", "none", "9007199254740992"} {
			t.Run(property+"/"+value, func(t *testing.T) {
				snapshot := collectCommon(context.Background(), cfg, func(context.Context, string, string, []string, *uint32) (map[string]string, error) {
					properties := commonProperties()
					if value == "missing" {
						delete(properties, property)
					} else {
						properties[property] = value
					}
					return properties, nil
				})
				root := snapshot.Roots[0]
				if err := snapshot.Validate(); err != nil || root.State != "unavailable" || root.UsedBytes != nil || root.DatasetBytes != nil || root.SnapshotBytes != nil || root.ChildDatasetBytes != nil || root.ReservationBytes != nil {
					t.Fatalf("invalid component became observed zero or partial total: %+v, %v", root, err)
				}
			})
		}
	}
}
