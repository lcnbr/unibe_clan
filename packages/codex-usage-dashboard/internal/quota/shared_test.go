package quota

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestSharedDatasetQueryIndependentOfUsersAndCommon(t *testing.T) {
	cfg := testConfig()
	calls := 0
	snapshot := collectShared(context.Background(), cfg, func(_ context.Context, binary, dataset string, properties []string, uid *uint32) (map[string]string, error) {
		calls++
		if binary != cfg.ZFSBin || dataset != cfg.SharedDataset || uid != nil || !reflect.DeepEqual(properties, []string{"referenced", "used", "refquota", "quota", "available", "usedbydataset", "usedbysnapshots", "usedbychildren", "usedbyrefreservation"}) {
			t.Fatal("shared host query escaped fixed dataset metadata")
		}
		return commonProperties(), nil
	})
	if calls != 1 || cfg.CommonDataset != "" || len(cfg.Users) != 2 || snapshot.Validate() != nil || snapshot.Scope != "shared" {
		t.Fatal("shared collection depends on common configuration or user count")
	}
	root := snapshot.Roots[0]
	if root.Path != "/shared" || *root.UsedBytes != 60 || *root.DatasetBytes != 40 || *root.SnapshotBytes != 12 {
		t.Fatalf("invalid dataset components: %+v", root)
	}
	for _, invalid := range []string{"query-failed", "missing", "-1", "9007199254740992"} {
		t.Run(invalid, func(t *testing.T) {
			s := collectShared(context.Background(), cfg, func(context.Context, string, string, []string, *uint32) (map[string]string, error) {
				if invalid == "query-failed" {
					return nil, errors.New("unavailable")
				}
				p := commonProperties()
				if invalid == "missing" {
					delete(p, "usedbysnapshots")
				} else {
					p["usedbysnapshots"] = invalid
				}
				return p, nil
			})
			if s.Validate() != nil || s.Roots[0].State != "unavailable" || s.Roots[0].SnapshotBytes != nil || s.Roots[0].UsedBytes != nil {
				t.Fatal("failed snapshot query became zero or partial accounting")
			}
		})
	}
}
