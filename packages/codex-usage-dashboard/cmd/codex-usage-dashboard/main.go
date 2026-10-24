package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	osuser "os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"codex-usage-dashboard/internal/activity"
	"codex-usage-dashboard/internal/cleanup"
	"codex-usage-dashboard/internal/collector"
	usagehistory "codex-usage-dashboard/internal/history"
	"codex-usage-dashboard/internal/hub"
	"codex-usage-dashboard/internal/notices"
	"codex-usage-dashboard/internal/quota"
	"codex-usage-dashboard/internal/storage"
	"codex-usage-dashboard/internal/web"
)

var version = "dev"

func main() {
	ctx, cancel := signalContext()
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "codex-usage-dashboard: %v\n", err)
		os.Exit(1)
	}
}

func signalContext() (context.Context, context.CancelFunc) {
	return signalNotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

var signalNotifyContext = func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, signals...)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("a mode is required")
	}
	switch args[0] {
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	case "collector":
		return runCollector(ctx, args[1:], stderr)
	case "storage-collector":
		return runStorageCollector(ctx, args[1:], stderr)
	case "common-storage-collector":
		return runCommonStorageCollector(ctx, args[1:], stderr)
	case "cleanup-worker":
		return runCleanupWorker(ctx, args[1:], stderr)
	case "filesystem-quota-collector":
		return runFilesystemQuotaCollector(ctx, args[1:], stderr)
	case "reset-notice-collector":
		return notices.RunCollector(ctx, args[1:], stdout, stderr)
	case "hook-report":
		return runHookReport(ctx, args[1:], os.Stdin, stdout, stderr)
	case "version", "--version", "-version":
		_, err := fmt.Fprintln(stdout, version)
		return err
	case "help", "--help", "-h":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown mode %q", args[0])
	}
}

func printUsage(writer io.Writer) {
	_, _ = fmt.Fprintln(writer, `Usage:
  codex-usage-dashboard serve [options]
  codex-usage-dashboard collector [options]
  codex-usage-dashboard storage-collector [options]
  codex-usage-dashboard common-storage-collector [options]
  codex-usage-dashboard cleanup-worker [options]
  codex-usage-dashboard filesystem-quota-collector [options]
  codex-usage-dashboard reset-notice-collector [options]
  codex-usage-dashboard hook-report --socket PATH
  codex-usage-dashboard version

The serve mode accepts snapshots only over a peer-authenticated Unix socket
and rejects non-loopback HTTP listeners.`)
}

func runHookReport(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("hook-report", flag.ContinueOnError)
	flags.SetOutput(stderr)
	socketPath := flags.String("socket", "", "dashboard activity Unix socket")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("hook-report accepts no positional arguments")
	}
	if *socketPath == "" || !filepath.IsAbs(*socketPath) {
		return errors.New("hook-report socket must be an absolute path")
	}
	return activity.Report(ctx, *socketPath, stdin, stdout)
}

type stringList []string

func (values *stringList) String() string { return strings.Join(*values, ",") }
func (values *stringList) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("user cannot be empty")
	}
	*values = append(*values, value)
	return nil
}

type hostList []string

func (values *hostList) String() string { return strings.Join(*values, ",") }
func (values *hostList) Set(value string) error {
	if value == "" {
		return errors.New("host cannot be empty")
	}
	*values = append(*values, value)
	return nil
}

type anchorList map[string]string

func (values *anchorList) String() string {
	if values == nil || len(*values) == 0 {
		return ""
	}
	entries := make([]string, 0, len(*values))
	for username, email := range *values {
		entries = append(entries, username+"="+email)
	}
	sort.Strings(entries)
	return strings.Join(entries, ",")
}

func (values *anchorList) Set(value string) error {
	parts := strings.SplitN(value, "=", 2)
	if len(parts) != 2 {
		return errors.New("anchor must use username=email")
	}
	username := strings.TrimSpace(parts[0])
	email := strings.TrimSpace(parts[1])
	if username == "" || email == "" || !strings.Contains(email, "@") {
		return errors.New("anchor must contain a username and account email")
	}
	if *values == nil {
		*values = make(anchorList)
	}
	if _, exists := (*values)[username]; exists {
		return fmt.Errorf("anchor user %q is repeated", username)
	}
	(*values)[username] = email
	return nil
}

type codexVersionTargetList map[string]string

func (values *codexVersionTargetList) String() string {
	if values == nil || len(*values) == 0 {
		return ""
	}
	entries := make([]string, 0, len(*values))
	for target, targetVersion := range *values {
		entries = append(entries, target+"="+targetVersion)
	}
	sort.Strings(entries)
	return strings.Join(entries, ",")
}

func (values *codexVersionTargetList) Set(value string) error {
	parts := strings.SplitN(value, "=", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || value != strings.TrimSpace(value) {
		return errors.New("Codex version target must use absolute-path=version")
	}
	if *values == nil {
		*values = make(codexVersionTargetList)
	}
	if _, exists := (*values)[parts[0]]; exists {
		return errors.New("Codex version target path is repeated")
	}
	(*values)[parts[0]] = parts[1]
	return nil
}

func runServe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listenAddress := flags.String("listen", "127.0.0.1:8787", "literal loopback HTTP address")
	socketPath := flags.String("socket", "/run/codex-usage-dashboard/ingest.sock", "collector ingest Unix socket")
	storageSocketPath := flags.String("storage-socket", "/run/codex-usage-dashboard/storage.sock", "storage collector ingest Unix socket")
	filesystemQuotaSocketPath := flags.String("filesystem-quota-socket", "/run/codex-usage-dashboard/filesystem-quota.sock", "root-only filesystem quota ingest Unix socket")
	commonStorageUser := flags.String("common-storage-user", "", "dedicated common metadata scanner service username")
	cleanupSocketDir := flags.String("cleanup-socket-dir", "", "administrator-enabled fixed per-user cleanup socket directory")
	activitySocketPath := flags.String("activity-socket", "/run/codex-usage-dashboard/activity.sock", "managed hook activity Unix socket")
	activitySocketGroup := flags.String("activity-socket-group", "", "group owning the managed hook activity socket")
	activityLease := flags.Duration("activity-lease", 30*time.Minute, "active-turn expiry without a hook event")
	staleAfter := flags.Duration("stale-after", 90*time.Second, "age after which last-good data is stale")
	historyFile := flags.String("history-file", "", "absolute file for retained reset history (empty keeps history in memory)")
	noticesFile := flags.String("notices-file", "/var/lib/codex-reset-notices/notices.json", "absolute optional reset notice file (empty disables notices)")
	historyRetention := flags.Duration("history-retention", 366*24*time.Hour, "completed reset history retention")
	maxPayload := flags.Int64("max-payload", 64<<10, "maximum snapshot size in bytes")
	demo := flags.Bool("demo", false, "seed preview-only account data")
	additionalAllowedHosts := hostList{}
	flags.Var(&additionalAllowedHosts, "allowed-host", "exact additional HTTP Host name or IP (repeatable; omit ports)")
	users := stringList{}
	flags.Var(&users, "user", "collector Linux username (repeatable)")
	anchors := anchorList{}
	flags.Var(&anchors, "anchor", "expected anchor mapping as username=email (repeatable)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("serve accepts no positional arguments")
	}
	if *cleanupSocketDir != "" && (*demo || *cleanupSocketDir != "/run/codex-safe-cleanup") {
		return errors.New("cleanup requires the fixed runtime socket directory and cannot run in demo mode")
	}
	if len(users) == 0 {
		users = stringList{
			"codex",
			"codex-1",
			"codex-2",
			"codex-3",
			"lcnbr",
			"nfink",
			"vhirschi",
			"zeno",
		}
	}
	listenHost, err := validateListenAddress(*listenAddress)
	if err != nil {
		return err
	}
	if *socketPath == "" || !filepath.IsAbs(*socketPath) {
		return errors.New("ingest socket must be an absolute path")
	}
	if *activitySocketPath == "" || !filepath.IsAbs(*activitySocketPath) {
		return errors.New("activity socket must be an absolute path")
	}
	if filepath.Clean(*activitySocketPath) == filepath.Clean(*socketPath) {
		return errors.New("activity and ingest sockets must use different paths")
	}
	if *storageSocketPath == "" || !filepath.IsAbs(*storageSocketPath) {
		return errors.New("storage socket must be an absolute path")
	}
	if filepath.Clean(*storageSocketPath) == filepath.Clean(*socketPath) || filepath.Clean(*storageSocketPath) == filepath.Clean(*activitySocketPath) {
		return errors.New("storage, activity and ingest sockets must use different paths")
	}
	if *filesystemQuotaSocketPath == "" || !filepath.IsAbs(*filesystemQuotaSocketPath) || filepath.Clean(*filesystemQuotaSocketPath) != *filesystemQuotaSocketPath {
		return errors.New("filesystem quota socket must be a clean absolute path")
	}
	for _, otherSocketPath := range []string{*socketPath, *storageSocketPath, *activitySocketPath} {
		if *filesystemQuotaSocketPath == filepath.Clean(otherSocketPath) {
			return errors.New("filesystem quota and other ingest sockets must use different paths")
		}
	}
	if *activityLease <= 0 || *activityLease > 24*time.Hour {
		return errors.New("activity-lease must be greater than zero and no more than 24 hours")
	}
	if *historyFile != "" && !filepath.IsAbs(*historyFile) {
		return errors.New("history file must be an absolute path")
	}
	if *noticesFile != "" && !filepath.IsAbs(*noticesFile) {
		return errors.New("notices file must be an absolute path")
	}
	if *maxPayload < 1024 || *maxPayload > 1<<20 {
		return errors.New("max-payload must be between 1024 and 1048576 bytes")
	}
	activitySocketGroupID, err := resolveGroupID(*activitySocketGroup)
	if err != nil {
		return err
	}

	identities, err := resolveIdentities(users, anchors)
	if err != nil {
		return err
	}
	state, err := hub.New(identities, *staleAfter)
	if err != nil {
		return err
	}
	if *commonStorageUser != "" {
		identity, lookupErr := osuser.Lookup(*commonStorageUser)
		if lookupErr != nil {
			return errors.New("common storage service user unavailable")
		}
		uid, parseErr := strconv.ParseUint(identity.Uid, 10, 32)
		if parseErr != nil {
			return errors.New("invalid common storage service UID")
		}
		if err := state.SetCommonStorageUID(uint32(uid)); err != nil {
			return err
		}
	}
	var cleanupManager *cleanup.Manager
	if *cleanupSocketDir != "" {
		cleanupManager, err = cleanup.New(ctx, users, cleanup.Client(*cleanupSocketDir))
		if err != nil {
			return err
		}
	}
	activityIdentities := make([]activity.Identity, 0, len(identities))
	for _, identity := range identities {
		activityIdentities = append(activityIdentities, activity.Identity{
			Username: identity.Username,
			UID:      identity.UID,
		})
	}
	activityTracker, err := activity.New(activityIdentities, *activityLease)
	if err != nil {
		return err
	}
	state.SetActivitySource(func() []hub.ActivityRef {
		turns := activityTracker.Snapshot()
		refs := make([]hub.ActivityRef, 0, len(turns))
		for _, turn := range turns {
			refs = append(refs, hub.ActivityRef{
				Username:  turn.Username,
				SessionID: turn.SessionID,
				StartedAt: turn.StartedAt,
				UpdatedAt: turn.UpdatedAt,
				Running:   turn.Running,
			})
		}
		return refs
	})
	retainedHistory, err := usagehistory.Open(*historyFile, *historyRetention)
	if err != nil {
		return err
	}
	state.SetHistory(retainedHistory)
	if *demo {
		state.SeedDemo()
	}
	resetNotices := notices.Open(*noticesFile)
	_ = resetNotices.Refresh(time.Now().UTC())

	allowedHosts := append([]string{listenHost}, additionalAllowedHosts...)
	handler, err := (hub.HTTPHandler{
		Hub:          state,
		History:      retainedHistory,
		Assets:       web.Files(),
		AllowedHosts: allowedHosts,
		Cleanup:      cleanupManager,
		Notices:      resetNotices,
	}).Handler()
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", *listenAddress)
	if err != nil {
		return errors.New("cannot open the loopback HTTP listener")
	}
	defer listener.Close()

	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       75 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ingest := &hub.IngestServer{
		Hub:            state,
		SocketPath:     *socketPath,
		MaxPayload:     *maxPayload,
		ReadTimeout:    5 * time.Second,
		MaxConnections: max(8, len(identities)*2),
	}
	activityIngest := &activity.Server{
		Tracker:        activityTracker,
		OnChange:       state.Refresh,
		SocketPath:     *activitySocketPath,
		SocketGroupID:  activitySocketGroupID,
		MaxConnections: max(8, len(identities)*2),
	}
	storageIngest := &hub.IngestServer{
		Hub:            state,
		SocketPath:     *storageSocketPath,
		Storage:        true,
		MaxPayload:     256 << 10,
		ReadTimeout:    5 * time.Second,
		MaxConnections: max(8, len(identities)*2),
	}
	filesystemQuotaIngest := &hub.IngestServer{
		Hub:             state,
		SocketPath:      *filesystemQuotaSocketPath,
		FilesystemQuota: true,
		MaxPayload:      64 << 10,
		ReadTimeout:     5 * time.Second,
		MaxConnections:  2,
	}

	serviceCtx, cancelServices := context.WithCancel(ctx)
	defer cancelServices()
	go resetNotices.Run(serviceCtx, 15*time.Second)
	errC := make(chan error, 5)
	go func() { errC <- ingest.Serve(serviceCtx) }()
	go func() { errC <- activityIngest.Serve(serviceCtx) }()
	go func() { errC <- storageIngest.Serve(serviceCtx) }()
	go func() { errC <- filesystemQuotaIngest.Serve(serviceCtx) }()
	go func() {
		err := httpServer.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errC <- err
	}()
	_, _ = fmt.Fprintf(stdout, "listening on http://%s\n", listener.Addr())

	var serviceErr error
	completed := 0
	select {
	case <-ctx.Done():
	case err := <-errC:
		completed++
		if err != nil {
			serviceErr = errors.New("dashboard service stopped")
		}
	}
	cancelServices()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	_ = httpServer.Close()
	for completed < 5 {
		select {
		case <-errC:
			completed++
		case <-shutdownCtx.Done():
			return errors.New("dashboard shutdown timed out")
		}
	}
	return serviceErr
}

func runCleanupWorker(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("cleanup-worker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	username := flags.String("username", "", "fixed cleanup account username")
	allowedUser := flags.String("allowed-user", "", "only permitted dashboard peer username")
	uvBin := flags.String("uv-bin", "", "fixed absolute uv executable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *username == "" || *allowedUser == "" || !filepath.IsAbs(*uvBin) {
		return errors.New("invalid cleanup worker arguments")
	}
	account, err := osuser.Lookup(*username)
	if err != nil || account.Uid != strconv.Itoa(os.Getuid()) || os.Getuid() == 0 {
		return errors.New("cleanup worker must run as its configured account")
	}
	peer, err := osuser.Lookup(*allowedUser)
	if err != nil {
		return errors.New("cleanup dashboard peer unavailable")
	}
	uid, err := strconv.ParseUint(peer.Uid, 10, 32)
	if err != nil || uid == 0 {
		return errors.New("invalid cleanup dashboard peer")
	}
	return cleanup.ServeConnection(ctx, os.Stdin, uint32(uid), *username, *uvBin)
}

func runCommonStorageCollector(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("common-storage-collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	socket := flags.String("socket", "/run/codex-usage-dashboard/storage.sock", "fixed storage ingest Unix socket")
	scanTimeout := flags.Duration("scan-timeout", 20*time.Second, "common metadata scan deadline")
	maxEntries := flags.Int("max-entries", 250000, "maximum inspected common metadata entries")
	ducBin := flags.String("duc-bin", "", "administrator-pinned Duc executable; enables complete cached indexing")
	databaseDir := flags.String("database-dir", "", "private service-owned Duc state directory")
	indexLock := flags.String("index-lock", "", "fixed read-only global indexing lock")
	indexMaxAge := flags.Duration("index-max-age", 6*time.Hour, "minimum interval between complete Duc indexes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*socket) || filepath.Clean(*socket) != *socket || *scanTimeout <= 0 || *maxEntries < 1 || *maxEntries > 250000 {
		return errors.New("invalid common storage collector arguments")
	}
	if err := validateDucArguments(*ducBin, *databaseDir, *indexLock, "/var/lib/codex-common-storage", *scanTimeout, *indexMaxAge); err != nil {
		return err
	}
	return storage.RunCommon(ctx, storage.Config{
		SocketPath: *socket, ScanTimeout: *scanTimeout, MaxEntries: *maxEntries,
		DucBin: *ducBin, DatabaseDir: *databaseDir, IndexLock: *indexLock, IndexMaxAge: *indexMaxAge,
	})
}

func runStorageCollector(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("storage-collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	username := flags.String("username", "", "fixed Linux username represented by this collector")
	socketPath := flags.String("socket", "/run/codex-usage-dashboard/storage.sock", "dashboard storage ingest Unix socket")
	homePath := flags.String("home-path", "", "account home directory")
	sharedPath := flags.String("shared-path", "", "account shared directory")
	scanTimeout := flags.Duration("scan-timeout", 20*time.Second, "total metadata walk time, divided equally between roots")
	maxEntries := flags.Int("max-entries", 250000, "maximum metadata entries inspected per root")
	ducBin := flags.String("duc-bin", "", "administrator-pinned Duc executable; enables complete cached indexing")
	databaseDir := flags.String("database-dir", "", "private service-owned Duc state directory")
	indexLock := flags.String("index-lock", "", "fixed read-only global indexing lock")
	indexMaxAge := flags.Duration("index-max-age", 6*time.Hour, "minimum interval between complete Duc indexes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("storage-collector accepts no positional arguments")
	}
	if strings.TrimSpace(*username) == "" || *username != strings.TrimSpace(*username) || strings.ContainsAny(*username, "/\\\x00\r\n") || *username == "." || *username == ".." {
		return errors.New("--username must be a nonempty Linux username")
	}
	if *socketPath == "" || !filepath.IsAbs(*socketPath) || filepath.Clean(*socketPath) != *socketPath {
		return errors.New("storage socket must be a clean absolute path")
	}
	if *homePath == "" {
		*homePath = filepath.Join("/home", *username)
	}
	if *sharedPath == "" {
		*sharedPath = filepath.Join("/shared", *username)
	}
	if *homePath != filepath.Join("/home", *username) || *sharedPath != filepath.Join("/shared", *username) {
		return errors.New("storage roots must be the account's /home/USERNAME and /shared/USERNAME directories")
	}
	if err := validateDucArguments(*ducBin, *databaseDir, *indexLock, "/var/lib/codex-storage-"+*username, *scanTimeout, *indexMaxAge); err != nil {
		return err
	}
	if *maxEntries <= 0 || *maxEntries > 250000 {
		return errors.New("max-entries must be between 1 and 250000")
	}
	return storage.Run(ctx, storage.Config{
		Username:    *username,
		SocketPath:  *socketPath,
		Roots:       []storage.RootConfig{{Label: "home", Path: *homePath}, {Label: "shared", Path: *sharedPath}},
		ScanTimeout: *scanTimeout,
		MaxEntries:  *maxEntries,
		DucBin:      *ducBin,
		DatabaseDir: *databaseDir,
		IndexLock:   *indexLock,
		IndexMaxAge: *indexMaxAge,
	})
}

// Only administrator-configured commands can choose the executable. State and
// lock paths are fixed independently of the inventory account's home contents.
func validateDucArguments(binary, database, lock, expectedDatabase string, timeout, maxAge time.Duration) error {
	if binary == "" {
		if database != "" || lock != "" {
			return errors.New("Duc database and lock require --duc-bin")
		}
		if timeout <= 0 || timeout > 20*time.Second {
			return errors.New("scan-timeout must be greater than zero and no more than 20 seconds for the legacy scanner")
		}
		return nil
	}
	if !filepath.IsAbs(binary) || filepath.Clean(binary) != binary || binary == "/" {
		return errors.New("duc-bin must be a clean absolute executable path")
	}
	if database != expectedDatabase || lock != "/run/codex-storage-index.lock" {
		return errors.New("Duc database-dir and index-lock must use fixed service state paths")
	}
	if timeout <= 0 || timeout > 2*time.Hour {
		return errors.New("scan-timeout must be greater than zero and no more than 2 hours for Duc")
	}
	if maxAge < time.Hour || maxAge > 24*time.Hour {
		return errors.New("index-max-age must be between 1 and 24 hours")
	}
	return nil
}

type filesystemQuotaUserList []quota.User

func (values *filesystemQuotaUserList) String() string {
	entries := make([]string, 0, len(*values))
	for _, user := range *values {
		entries = append(entries, user.Username+"="+strconv.FormatUint(uint64(user.UID), 10))
	}
	return strings.Join(entries, ",")
}

func (values *filesystemQuotaUserList) Set(value string) error {
	parts := strings.SplitN(value, "=", 2)
	if len(parts) != 2 || parts[0] == "" || len(parts[0]) > 64 || value != strings.TrimSpace(value) {
		return errors.New("filesystem quota user must use username=UID")
	}
	for index, character := range parts[0] {
		if (character >= 'a' && character <= 'z') || character == '_' || (index > 0 && ((character >= '0' && character <= '9') || character == '-')) {
			continue
		}
		return errors.New("filesystem quota user must contain a valid Linux username")
	}
	uid, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil || uid == 0 || parts[1] != strconv.FormatUint(uid, 10) {
		return errors.New("filesystem quota user must contain a nonzero numeric UID")
	}
	for _, user := range *values {
		if user.Username == parts[0] || user.UID == uint32(uid) {
			return errors.New("filesystem quota usernames and UIDs must not be repeated")
		}
	}
	*values = append(*values, quota.User{Username: parts[0], UID: uint32(uid)})
	return nil
}

var runFilesystemQuota = quota.Run

func runFilesystemQuotaCollector(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("filesystem-quota-collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	socketPath := flags.String("socket", "/run/codex-usage-dashboard/filesystem-quota.sock", "dashboard root-only filesystem quota ingest Unix socket")
	zfsBin := flags.String("zfs-bin", "", "absolute path of the trusted ZFS executable")
	homeDatasetPrefix := flags.String("home-dataset-prefix", "zroot/local/home", "dataset prefix containing per-user home datasets")
	sharedDataset := flags.String("shared-dataset", "zroot/local/shared", "dataset carrying per-UID shared storage accounting")
	commonDataset := flags.String("common-dataset", "", "optional fixed dataset mounted at /common")
	users := filesystemQuotaUserList{}
	flags.Var(&users, "user", "configured normal user as username=UID (repeatable)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("filesystem-quota-collector accepts no positional arguments")
	}
	if *socketPath == "" || !filepath.IsAbs(*socketPath) || filepath.Clean(*socketPath) != *socketPath {
		return errors.New("filesystem quota socket must be a clean absolute path")
	}
	if *zfsBin == "" || !filepath.IsAbs(*zfsBin) || filepath.Clean(*zfsBin) != *zfsBin {
		return errors.New("zfs-bin must be a clean absolute path")
	}
	if len(users) == 0 {
		return errors.New("at least one --user username=UID is required")
	}
	datasets := []string{*homeDatasetPrefix, *sharedDataset}
	if *commonDataset != "" {
		datasets = append(datasets, *commonDataset)
	}
	for _, dataset := range datasets {
		if dataset == "" || filepath.IsAbs(dataset) || filepath.Clean(dataset) != dataset || !strings.Contains(dataset, "/") || strings.ContainsAny(dataset, "@#\\\x00\r\n\t ") || strings.HasPrefix(dataset, "-") {
			return errors.New("dataset names must be clean pool/dataset names")
		}
	}
	return runFilesystemQuota(ctx, quota.Config{
		SocketPath:        *socketPath,
		ZFSBin:            *zfsBin,
		HomeDatasetPrefix: *homeDatasetPrefix,
		SharedDataset:     *sharedDataset,
		CommonDataset:     *commonDataset,
		Users:             []quota.User(users),
	})
}

func resolveGroupID(name string) (*int, error) {
	if name == "" {
		return nil, nil
	}
	group, err := osuser.LookupGroup(name)
	if err != nil {
		return nil, fmt.Errorf("activity socket group %q does not exist", name)
	}
	groupID, err := strconv.ParseUint(group.Gid, 10, 32)
	if err != nil || groupID > uint64(^uint(0)>>1) {
		return nil, fmt.Errorf("activity socket group %q has an invalid GID", name)
	}
	result := int(groupID)
	return &result, nil
}

func resolveIdentities(usernames []string, anchors anchorList) ([]hub.Identity, error) {
	identities := make([]hub.Identity, 0, len(usernames))
	seen := make(map[string]bool, len(usernames))
	for _, username := range usernames {
		entry, err := osuser.Lookup(username)
		if err != nil {
			return nil, fmt.Errorf("Linux user %q does not exist", username)
		}
		uid, err := strconv.ParseUint(entry.Uid, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("Linux user %q has an invalid UID", username)
		}
		seen[username] = true
		identities = append(identities, hub.Identity{
			Username:      username,
			UID:           uint32(uid),
			ExpectedEmail: anchors[username],
		})
	}
	for username := range anchors {
		if !seen[username] {
			return nil, fmt.Errorf("anchor user %q is not a configured collector", username)
		}
	}
	return identities, nil
}

func validateListenAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" {
		return "", errors.New("listen must be a host:port address")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("listen must use a literal loopback IP address")
	}
	numericPort, err := strconv.ParseUint(port, 10, 16)
	if err != nil || numericPort == 0 {
		return "", errors.New("listen port must be between 1 and 65535")
	}
	return ip.String(), nil
}

func runCollector(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	username := flags.String("username", "", "fixed Linux username represented by this collector")
	codexPath := flags.String("codex-bin", "codex", "pinned Codex CLI executable")
	socketPath := flags.String("socket", "/run/codex-usage-dashboard/ingest.sock", "dashboard ingest Unix socket")
	authPath := flags.String("auth-file", "", "auth file whose metadata triggers process recycling")
	pollInterval := flags.Duration("poll-interval", 30*time.Second, "full refresh interval")
	recycleInterval := flags.Duration("recycle-interval", 5*time.Minute, "app-server recycle interval")
	statInterval := flags.Duration("stat-interval", 5*time.Second, "auth metadata check interval")
	requestTimeout := flags.Duration("request-timeout", 10*time.Second, "app-server request timeout")
	publishTimeout := flags.Duration("publish-timeout", 5*time.Second, "Unix socket publish timeout")
	maxPayload := flags.Int("max-payload", 64<<10, "maximum snapshot size in bytes")
	versionTargets := codexVersionTargetList{}
	flags.Var(&versionTargets, "codex-version-target", "trusted Codex executable as absolute-path=version (repeatable)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("collector accepts no positional arguments")
	}
	if strings.TrimSpace(*username) == "" {
		return errors.New("--username is required")
	}
	logger := log.New(stderr, "", log.LstdFlags|log.LUTC)
	instance, err := collector.New(collector.Config{
		Username:            *username,
		CodexPath:           *codexPath,
		SocketPath:          *socketPath,
		AuthPath:            *authPath,
		CodexVersionTargets: map[string]string(versionTargets),
		PollInterval:        *pollInterval,
		RecycleInterval:     *recycleInterval,
		StatInterval:        *statInterval,
		RequestTimeout:      *requestTimeout,
		PublishTimeout:      *publishTimeout,
		MaxPayload:          *maxPayload,
		Logger:              logger,
	})
	if err != nil {
		return err
	}
	return instance.Run(ctx)
}
