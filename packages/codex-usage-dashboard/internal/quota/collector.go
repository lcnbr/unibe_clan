// Package quota collects authoritative ZFS accounting without traversing
// directories or opening account files. It is run by a root-only system unit.
package quota

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"codex-usage-dashboard/internal/model"
)

const (
	maxUsers       = 128
	maxQueryOutput = 64 << 10
	queryTimeout   = 2 * time.Second
	collectTimeout = 20 * time.Second
	runTimeout     = 30 * time.Second
)

type User struct {
	Username string
	UID      uint32
}

type Config struct {
	SocketPath        string
	ZFSBin            string
	HomeDatasetPrefix string
	SharedDataset     string
	CommonDataset     string
	Users             []User
}

var usernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,63}$`)

func (cfg Config) validate() error {
	if cfg.SocketPath == "" || !filepath.IsAbs(cfg.SocketPath) || filepath.Clean(cfg.SocketPath) != cfg.SocketPath ||
		cfg.ZFSBin == "" || !filepath.IsAbs(cfg.ZFSBin) || filepath.Clean(cfg.ZFSBin) != cfg.ZFSBin {
		return errors.New("quota collector requires absolute configured socket and ZFS binary paths")
	}
	if !model.ValidZFSDataset(cfg.HomeDatasetPrefix) || !model.ValidZFSDataset(cfg.SharedDataset) || len(cfg.Users) == 0 || len(cfg.Users) > maxUsers {
		return errors.New("invalid quota collector datasets or users")
	}
	if cfg.CommonDataset != "" && !model.ValidZFSDataset(cfg.CommonDataset) {
		return errors.New("invalid common quota dataset")
	}
	names, uids := make(map[string]bool), make(map[uint32]bool)
	for _, user := range cfg.Users {
		if !usernamePattern.MatchString(user.Username) || user.UID == 0 || names[user.Username] || uids[user.UID] || !model.ValidZFSDataset(cfg.HomeDatasetPrefix+"/"+user.Username) {
			return errors.New("invalid or duplicate quota collector user")
		}
		names[user.Username], uids[user.UID] = true, true
	}
	return nil
}

// Run queries a fixed inventory and publishes one small snapshot per account.
// Neither socket input nor HTTP requests can choose a dataset or executable.
// Failed/missing queries are represented as unavailable, never as zero usage.
func Run(ctx context.Context, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	snapshots := collect(bounded, cfg, queryZFS)
	if bounded.Err() != nil {
		return bounded.Err()
	}
	var failed bool
	for _, snapshot := range snapshots {
		if err := publish(bounded, cfg.SocketPath, snapshot); err != nil {
			failed = true
		}
		if bounded.Err() != nil {
			return bounded.Err()
		}
	}
	if cfg.CommonDataset != "" {
		if err := publishSnapshot(bounded, cfg.SocketPath, collectCommon(bounded, cfg, queryZFS)); err != nil {
			failed = true
		}
	}
	if err := publishSnapshot(bounded, cfg.SocketPath, collectShared(bounded, cfg, queryZFS)); err != nil {
		failed = true
	}
	if failed {
		return errPublish
	}
	return nil
}

// The common query is independent of directory enumeration and never opens
// /common. Configuration fixes the dataset; input cannot choose properties.
func collectCommon(ctx context.Context, cfg Config, query zfsQuery) model.CommonFilesystemQuotaSnapshot {
	root := collectDatasetRoot(ctx, cfg, query, "common", cfg.CommonDataset)
	return model.CommonFilesystemQuotaSnapshot{SchemaVersion: model.FilesystemQuotaSchemaVersion, Scope: "common", ObservedAt: time.Now().UTC(), Roots: []model.FilesystemQuotaRoot{root}}
}

func collectShared(ctx context.Context, cfg Config, query zfsQuery) model.SharedFilesystemQuotaSnapshot {
	root := collectDatasetRoot(ctx, cfg, query, "shared", cfg.SharedDataset)
	return model.SharedFilesystemQuotaSnapshot{SchemaVersion: model.FilesystemQuotaSchemaVersion, Scope: "shared", ObservedAt: time.Now().UTC(), Roots: []model.FilesystemQuotaRoot{root}}
}

func collectDatasetRoot(ctx context.Context, cfg Config, query zfsQuery, label, dataset string) model.FilesystemQuotaRoot {
	root := unavailableRoot(label, "/"+label, dataset, "dataset")
	properties, err := queryBounded(ctx, query, cfg.ZFSBin, dataset,
		[]string{"referenced", "used", "refquota", "quota", "available", "usedbydataset", "usedbysnapshots", "usedbychildren", "usedbyrefreservation"}, nil)
	if err == nil {
		if observed, queryErr := datasetRoot(label, "/"+label, dataset, properties); queryErr == nil {
			// Host storage reports total consumption, separately from the live
			// dataset. Account homes retain their refquota/referenced semantics.
			for _, component := range []struct {
				property string
				value    **int64
			}{
				{"used", &observed.UsedBytes},
				{"usedbydataset", &observed.DatasetBytes},
				{"usedbysnapshots", &observed.SnapshotBytes},
				{"usedbychildren", &observed.ChildDatasetBytes},
				{"usedbyrefreservation", &observed.ReservationBytes},
			} {
				*component.value, queryErr = propertyBytes(properties, component.property, false)
				if queryErr != nil {
					break
				}
			}
			if queryErr == nil {
				root = observed
			}
		}
	}
	return root
}

type zfsQuery func(context.Context, string, string, []string, *uint32) (map[string]string, error)

func collect(ctx context.Context, cfg Config, query zfsQuery) []model.FilesystemQuotaSnapshot {
	bounded, cancel := context.WithTimeout(ctx, collectTimeout)
	defer cancel()
	snapshots := make([]model.FilesystemQuotaSnapshot, 0, len(cfg.Users))
	for _, user := range cfg.Users {
		homeDataset := cfg.HomeDatasetPrefix + "/" + user.Username
		home := unavailableRoot("home", "/home/"+user.Username, homeDataset, "dataset")
		homeProperties, homeErr := queryBounded(bounded, query, cfg.ZFSBin, homeDataset, []string{"referenced", "used", "refquota", "quota", "available"}, nil)
		if homeErr == nil {
			if observed, err := homeRoot(user.Username, homeDataset, homeProperties); err == nil {
				home = observed
			}
		}
		sharedRoot := unavailableRoot("shared", "/shared/"+user.Username, cfg.SharedDataset, "user")
		uid := strconv.FormatUint(uint64(user.UID), 10)
		// Unprivileged ZFS readers may inspect only their own user accounting.
		// Drop the child's UID to the fixed inventory account, rather than
		// granting CAP_SYS_ADMIN or privileged filesystem read capabilities.
		shared, sharedErr := queryBounded(bounded, query, cfg.ZFSBin, cfg.SharedDataset,
			[]string{"available", "userused@" + uid, "userquota@" + uid}, &user.UID)
		if sharedErr == nil {
			if observed, err := userRoot(user, cfg.SharedDataset, shared); err == nil {
				sharedRoot = observed
			}
		}
		snapshots = append(snapshots, model.FilesystemQuotaSnapshot{
			SchemaVersion: model.FilesystemQuotaSchemaVersion, Username: user.Username, ObservedAt: time.Now().UTC(),
			Roots: []model.FilesystemQuotaRoot{home, sharedRoot},
		})
	}
	return snapshots
}

func queryBounded(ctx context.Context, query zfsQuery, binary, dataset string, properties []string, uid *uint32) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bounded, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return query(bounded, binary, dataset, properties, uid)
}

func unavailableRoot(label, path, dataset, scope string) model.FilesystemQuotaRoot {
	return model.FilesystemQuotaRoot{Label: label, Path: path, State: "unavailable", Dataset: dataset, Scope: scope, QuotaKind: "none"}
}

func homeRoot(username, dataset string, properties map[string]string) (model.FilesystemQuotaRoot, error) {
	return datasetRoot("home", "/home/"+username, dataset, properties)
}

func datasetRoot(label, path, dataset string, properties map[string]string) (model.FilesystemQuotaRoot, error) {
	root := unavailableRoot(label, path, dataset, "dataset")
	referenced, err := propertyBytes(properties, "referenced", false)
	if err != nil {
		return root, err
	}
	used, err := propertyBytes(properties, "used", false)
	if err != nil {
		return root, err
	}
	refquota, err := propertyBytes(properties, "refquota", true)
	if err != nil {
		return root, err
	}
	quota, err := propertyBytes(properties, "quota", true)
	if err != nil {
		return root, err
	}
	available, err := propertyBytes(properties, "available", false)
	if err != nil {
		return root, err
	}
	root.State, root.UsedBytes, root.AvailableBytes, root.FilesystemAvailableBytes = "ok", referenced, available, available
	if refquota != nil {
		root.QuotaKind, root.QuotaBytes = "refquota", refquota
	} else if quota != nil {
		root.QuotaKind, root.QuotaBytes, root.UsedBytes = "quota", quota, used
	}
	return root, nil
}

func userRoot(user User, dataset string, properties map[string]string) (model.FilesystemQuotaRoot, error) {
	root := unavailableRoot("shared", "/shared/"+user.Username, dataset, "user")
	uid := strconv.FormatUint(uint64(user.UID), 10)
	used, err := propertyBytes(properties, "userused@"+uid, false)
	if err != nil {
		return root, err
	}
	quota, err := propertyBytes(properties, "userquota@"+uid, true)
	if err != nil {
		return root, err
	}
	available, err := propertyBytes(properties, "available", false)
	if err != nil {
		return root, err
	}
	root.State, root.UsedBytes, root.QuotaBytes, root.FilesystemAvailableBytes = "ok", used, quota, available
	free := *available
	if quota != nil {
		root.QuotaKind = "userquota"
		remaining := int64(0)
		if *used < *quota {
			remaining = *quota - *used
		}
		if remaining < free {
			free = remaining
		}
	}
	root.AvailableBytes = &free
	return root, nil
}

func propertyBytes(properties map[string]string, property string, unlimited bool) (*int64, error) {
	raw, exists := properties[property]
	if !exists {
		return nil, errors.New("missing ZFS property")
	}
	if unlimited && (raw == "none" || raw == "0") {
		return nil, nil
	}
	if len(raw) == 0 || len(raw) > 16 {
		return nil, errors.New("invalid ZFS numeric property")
	}
	for _, digit := range raw {
		if digit < '0' || digit > '9' {
			return nil, errors.New("invalid ZFS numeric property")
		}
	}
	number, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || number > model.MaxStorageBytes {
		return nil, errors.New("ZFS numeric property exceeds safe range")
	}
	return &number, nil
}

type boundedOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (output *boundedOutput) Len() int       { return output.buffer.Len() }
func (output *boundedOutput) String() string { return output.buffer.String() }

func (output *boundedOutput) Write(data []byte) (int, error) {
	if len(data) > maxQueryOutput-output.Len() {
		output.overflow = true
		return 0, errors.New("ZFS output exceeds limit")
	}
	return output.buffer.Write(data)
}

func queryZFS(ctx context.Context, binary, dataset string, properties []string, uid *uint32) (map[string]string, error) {
	// No shell, PATH lookup, recursion, account content reads, or user input.
	command := exec.CommandContext(ctx, binary, "get", "-Hp", "-o", "property,value", strings.Join(properties, ","), dataset)
	if uid != nil {
		if *uid == 0 {
			return nil, errors.New("user quota query cannot retain root UID")
		}
		command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: *uid, Gid: uint32(os.Getgid()), NoSetGroups: true}}
	}
	command.WaitDelay = 200 * time.Millisecond
	var output boundedOutput
	command.Stdout = &output
	if err := command.Run(); err != nil || output.overflow {
		return nil, errors.New("ZFS query unavailable")
	}
	return parseZFSOutput(output.String(), properties)
}

func parseZFSOutput(output string, properties []string) (map[string]string, error) {
	expected := make(map[string]bool, len(properties))
	for _, property := range properties {
		expected[property] = true
	}
	values := make(map[string]string, len(properties))
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 2 || !expected[fields[0]] {
			return nil, errors.New("unexpected ZFS output")
		}
		if _, duplicate := values[fields[0]]; duplicate {
			return nil, errors.New("duplicate ZFS output")
		}
		values[fields[0]] = fields[1]
	}
	if len(values) != len(expected) {
		return nil, errors.New("incomplete ZFS output")
	}
	return values, nil
}
