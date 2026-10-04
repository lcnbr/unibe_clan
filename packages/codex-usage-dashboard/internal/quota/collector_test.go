package quota

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func testConfig() Config {
	return Config{SocketPath: "/run/dashboard/quota.sock", ZFSBin: "/nix/store/example/bin/zfs", HomeDatasetPrefix: "tank/home", SharedDataset: "tank/shared", Users: []User{{Username: "codex", UID: 123}, {Username: "lcnbr", UID: 124}}}
}

func homeProperties() map[string]string {
	return map[string]string{"referenced": "40", "used": "60", "refquota": "50", "quota": "none", "available": "7"}
}

func TestCollectorFixedQueriesAndPartialMissingDataset(t *testing.T) {
	cfg := testConfig()
	var datasets []string
	query := func(ctx context.Context, binary, dataset string, properties []string, uid *uint32) (map[string]string, error) {
		if binary != cfg.ZFSBin {
			t.Fatal("collector changed absolute configured binary")
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > queryTimeout {
			t.Fatal("query lacks deadline")
		}
		datasets = append(datasets, dataset)
		switch dataset {
		case "tank/shared":
			if uid == nil || (*uid != 123 && *uid != 124) {
				t.Fatal("shared query did not drop to configured account UID")
			}
			if *uid == 123 && !reflect.DeepEqual(properties, []string{"available", "userused@123", "userquota@123"}) ||
				*uid == 124 && !reflect.DeepEqual(properties, []string{"available", "userused@124", "userquota@124"}) {
				t.Fatalf("shared user properties not exact numeric UID: %#v", properties)
			}
			return map[string]string{"available": "100", "userused@123": "30", "userquota@123": "50", "userused@124": "20", "userquota@124": "none"}, nil
		case "tank/home/codex":
			if uid != nil {
				t.Fatal("home dataset query switched UID")
			}
			if !reflect.DeepEqual(properties, []string{"referenced", "used", "refquota", "quota", "available"}) {
				t.Fatal("wrong home properties")
			}
			return homeProperties(), nil
		case "tank/home/lcnbr":
			return nil, errors.New("missing dataset")
		default:
			t.Fatal("collector requested unconfigured dataset")
			return nil, errors.New("unexpected")
		}
	}
	snapshots := collect(context.Background(), cfg, query)
	if !reflect.DeepEqual(datasets, []string{"tank/home/codex", "tank/shared", "tank/home/lcnbr", "tank/shared"}) || len(snapshots) != 2 {
		t.Fatal("unexpected query inventory")
	}
	for _, snapshot := range snapshots {
		if err := snapshot.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if home := snapshots[0].Roots[0]; home.State != "ok" || *home.UsedBytes != 40 || *home.QuotaBytes != 50 || *home.AvailableBytes != 7 || home.QuotaKind != "refquota" {
		t.Fatal("home refquota accounting is not authoritative")
	}
	if shared := snapshots[0].Roots[1]; *shared.UsedBytes != 30 || *shared.AvailableBytes != 20 || *shared.FilesystemAvailableBytes != 100 || shared.QuotaKind != "userquota" {
		t.Fatal("shared user quota remaining space incorrect")
	}
	if home := snapshots[1].Roots[0]; home.State != "unavailable" || home.UsedBytes != nil || home.QuotaBytes != nil || home.AvailableBytes != nil {
		t.Fatal("missing home invented zero/unlimited usage")
	}
	if shared := snapshots[1].Roots[1]; shared.QuotaBytes != nil || *shared.AvailableBytes != 100 || shared.QuotaKind != "none" {
		t.Fatal("unlimited shared account does not expose filesystem availability")
	}
}

func TestHomeQuotaFallbackAndUnlimited(t *testing.T) {
	properties := homeProperties()
	properties["refquota"], properties["quota"] = "none", "80"
	root, err := homeRoot("codex", "tank/home/codex", properties)
	if err != nil || root.QuotaKind != "quota" || *root.UsedBytes != 60 || *root.QuotaBytes != 80 || *root.AvailableBytes != 7 {
		t.Fatal("quota must use used, including snapshots/children, and actual available")
	}
	properties["quota"] = "0"
	root, err = homeRoot("codex", "tank/home/codex", properties)
	if err != nil || root.QuotaKind != "none" || root.QuotaBytes != nil || *root.UsedBytes != 40 {
		t.Fatal("unlimited home accounting incorrect")
	}
}

func TestSharedAvailableClampedByPoolAndOverQuota(t *testing.T) {
	for _, tc := range []struct {
		used, limit, pool string
		free              int64
	}{{"40", "50", "3", 3}, {"55", "50", "100", 0}} {
		root, err := userRoot(User{Username: "codex", UID: 123}, "tank/shared", map[string]string{"userused@123": tc.used, "userquota@123": tc.limit, "available": tc.pool})
		if err != nil || *root.AvailableBytes != tc.free {
			t.Fatal("shared free exceeds quota/pool or underflows")
		}
	}
}

func TestNumericPropertiesBoundedAndMissingNeverZero(t *testing.T) {
	for _, raw := range []string{"", "-", "-1", "+1", "1.0", " 1", "1 ", "10G", "9007199254740992", "18446744073709551615", "none"} {
		if _, err := propertyBytes(map[string]string{"used": raw}, "used", false); err == nil {
			t.Fatalf("invalid used number %q accepted", raw)
		}
	}
	if _, err := propertyBytes(map[string]string{}, "used", false); err == nil {
		t.Fatal("missing property became zero")
	}
	for _, raw := range []string{"0", "9007199254740991"} {
		if number, err := propertyBytes(map[string]string{"used": raw}, "used", false); err != nil || number == nil || *number > model.MaxStorageBytes {
			t.Fatal("valid bounded used number rejected")
		}
	}
	for _, raw := range []string{"0", "none"} {
		if number, err := propertyBytes(map[string]string{"quota": raw}, "quota", true); err != nil || number != nil {
			t.Fatal("unlimited property not distinct from observed zero")
		}
	}
}

func TestConfigRejectsUserAndDatasetInjection(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.ZFSBin = "zfs" },
		func(c *Config) { c.HomeDatasetPrefix = "tank/home@snap" },
		func(c *Config) { c.SharedDataset = "-r" },
		func(c *Config) { c.Users[0].Username = "../someone" },
		func(c *Config) { c.Users[0].UID = 0 },
		func(c *Config) { c.Users[1].UID = c.Users[0].UID },
		func(c *Config) { c.Users[1].Username = c.Users[0].Username },
	} {
		cfg := testConfig()
		mutate(&cfg)
		if cfg.validate() == nil {
			t.Fatal("invalid quota collector config accepted")
		}
	}
	if err := testConfig().validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledCollectDoesNotExecuteQueriesAndReturnsUnknown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snapshots := collect(ctx, testConfig(), func(context.Context, string, string, []string, *uint32) (map[string]string, error) {
		t.Fatal("canceled collector executed a query")
		return nil, nil
	})
	for _, snapshot := range snapshots {
		for _, root := range snapshot.Roots {
			if root.State != "unavailable" || root.UsedBytes != nil {
				t.Fatal("canceled query invented usage")
			}
		}
	}
}

func TestZFSOutputBound(t *testing.T) {
	var output boundedOutput
	if _, bypass := any(&output).(io.ReaderFrom); bypass {
		t.Fatal("output exposes a ReaderFrom path that could bypass its size limit")
	}
	if _, err := output.Write(make([]byte, maxQueryOutput)); err != nil {
		t.Fatal(err)
	}
	if _, err := output.Write([]byte{0}); err == nil || !output.overflow || output.Len() != maxQueryOutput {
		t.Fatal("ZFS command output was not bounded")
	}
}

func TestZFSPropertyOutputStrictAndPermissionDeniedNotZero(t *testing.T) {
	properties := []string{"available", "userused@123", "userquota@123"}
	valid := "available\t100\nuserused@123\t30\nuserquota@123\t0\n"
	if _, err := parseZFSOutput(valid, properties); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		"", "available\t100\n", valid + "available\t100\n", valid + "userused@999\t0\n",
		"available 100\nuserused@123\t30\nuserquota@123\t0\n", valid + "\n",
	} {
		if _, err := parseZFSOutput(invalid, properties); err == nil {
			t.Fatal("malformed, unexpected or missing ZFS property output accepted")
		}
	}
	denied, err := parseZFSOutput("available\t100\nuserused@123\t-\nuserquota@123\t-\n", properties)
	if err != nil {
		t.Fatal(err)
	}
	root, err := userRoot(User{Username: "codex", UID: 123}, "tank/shared", denied)
	if err == nil || root.State != "unavailable" || root.UsedBytes != nil || root.QuotaBytes != nil || root.AvailableBytes != nil {
		t.Fatal("unreadable user-accounting properties became zero or unlimited")
	}
}
