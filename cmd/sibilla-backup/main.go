// Command sibilla-backup is what runs next to WAL-G in the backup image: the
// sidecars of a project's Postgres and of the platform's, the restores' steps,
// the platform dump and the prefix check.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"sibilla/internal/backup"
)

// settingsDir is where the pod mounts the backup Secret.
const settingsDir = "/etc/sibilla-backup"

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sibilla-backup sidecar|storage-sidecar|prepare|plan|restore-fetch|restore-files|restore-serve|wal-fetch|platform-dump|platform-sidecar|platform-prepare|platform-plan|platform-fetch|claim-prefix")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "sidecar":
		err = runSidecar(ctx)
	case "storage-sidecar":
		err = runStorageSidecar(ctx)
	case "prepare":
		err = runPrepare(args)
	case "plan":
		err = runPlan(ctx, args)
	case "restore-fetch":
		err = runRestoreFetch(ctx, args)
	case "restore-files":
		err = runRestoreFiles(ctx, args)
	case "restore-serve":
		err = runRestoreServe(ctx, args)
	case "wal-fetch":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: sibilla-backup wal-fetch <file name> <destination>")
			os.Exit(2)
		}
		os.Exit(backup.FetchWAL(args[0], args[1]))
	case "platform-dump":
		err = runPlatformDump(ctx, args)
	case "platform-sidecar":
		err = runPlatformSidecar(ctx)
	case "platform-prepare":
		err = runPlatformPrepare(args)
	case "platform-plan":
		err = runPlatformPlan(ctx, args)
	case "platform-fetch":
		err = runPlatformFetch(ctx, args)
	case "claim-prefix":
		err = runClaimPrefix(ctx, args)
	case "wal-g":
		err = runWALG(args)
	default:
		fmt.Fprintf(os.Stderr, "sibilla-backup: unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		log.Printf("FAILED: %v", err)
		os.Exit(1)
	}
}

func runSidecar(ctx context.Context) error {
	settings, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
	if err != nil {
		return err
	}
	ref := os.Getenv("SIBILLA_PROJECT_REF")
	if ref == "" {
		return fmt.Errorf("SIBILLA_PROJECT_REF is empty")
	}
	generation, err := backup.ParseGeneration(os.Getenv(backup.GenerationEnv))
	if err != nil {
		return err
	}
	secrets := "/var/run/sibilla/secrets/"
	walg := backup.NewWALG(settings, backup.ArchivePath(settings.Prefix, ref, generation))
	walg.Reload = func() ([]string, error) {
		current, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
		if err != nil {
			return nil, err
		}
		return current.Env(backup.ArchivePath(current.Prefix, ref, generation)), nil
	}
	sidecar := &backup.Sidecar{
		WALG:      walg,
		Ref:       ref,
		Spool:     "/var/lib/postgresql/" + backup.SpoolDir,
		PGData:    "/var/lib/postgresql/data",
		CustomDir: "/etc/postgresql-custom",
		KeyFile:   settings.KeyPath,
		SecretDirs: map[string]string{
			backup.BundleJWT:       secrets + backup.BundleJWT,
			backup.BundleKeys:      secrets + backup.BundleKeys,
			backup.BundleDatabase:  secrets + backup.BundleDatabase,
			backup.BundleFunctions: secrets + backup.BundleFunctions,
		},
		Logger: log.Default(),
	}
	log.Printf("backing up %s to %s", ref, backup.ArchivePath(settings.Prefix, ref, generation))
	return sidecar.Run(ctx)
}

// storageRoot is where the Storage pod mounts its files, read-only for the sidecar.
const storageRoot = "/var/lib/storage"

func runStorageSidecar(ctx context.Context) error {
	settings, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
	if err != nil {
		return err
	}
	ref := os.Getenv("SIBILLA_PROJECT_REF")
	tenant := os.Getenv(backup.TenantEnv)
	if ref == "" || tenant == "" {
		return fmt.Errorf("SIBILLA_PROJECT_REF and %s must both be set", backup.TenantEnv)
	}
	generation, err := backup.ParseGeneration(os.Getenv(backup.GenerationEnv))
	if err != nil {
		return err
	}
	walg := backup.NewWALG(settings, backup.ArchivePath(settings.Prefix, ref, generation))
	walg.Reload = func() ([]string, error) {
		current, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
		if err != nil {
			return nil, err
		}
		return current.Env(backup.ArchivePath(current.Prefix, ref, generation)), nil
	}
	sidecar := &backup.FilesSidecar{
		WALG: walg, Ref: ref, Tenant: tenant, Root: storageRoot, KeyFile: settings.KeyPath, Logger: log.Default(),
	}
	log.Printf("backing up the Storage files of %s to %s/%s", ref, backup.ArchivePath(settings.Prefix, ref, generation), backup.FilesFolder)
	return sidecar.Run(ctx)
}

func runPrepare(args []string) error {
	flags := flag.NewFlagSet("prepare", flag.ContinueOnError)
	root := flags.String("root", "/pvc", "where the project's volume is mounted")
	restore := flags.Bool("restore", false, "also make the data and custom folders of a restore")
	copySelf := flags.String("copy-self", "", "copy this binary here, for the restore_command")
	if err := flags.Parse(args); err != nil {
		return err
	}
	dirs := []string{backup.SpoolDir}
	if *restore {
		dirs = append(dirs, backup.DataDir, backup.CustomDir)
	}
	if err := backup.Prepare(*root, dirs...); err != nil {
		return err
	}
	if *copySelf != "" {
		return backup.CopySelf(*copySelf)
	}
	return nil
}

func storageFlags(name string, args []string) (*flag.FlagSet, *string) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	storage := flags.String("storage", "", "the project's path in the bucket")
	return flags, storage
}

func runPlan(ctx context.Context, args []string) error {
	flags, storage := storageFlags("plan", args)
	targetValue := flags.String("target", "latest", "latest, or an RFC 3339 time")
	if err := flags.Parse(args); err != nil {
		return err
	}
	target, err := backup.ParseTarget(*targetValue)
	if err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, "")
	if err != nil {
		return err
	}
	plan, err := backup.MakePlan(ctx, backup.NewWALG(settings, *storage), target)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}

func runRestoreFetch(ctx context.Context, args []string) error {
	flags, storage := storageFlags("restore-fetch", args)
	root := flags.String("root", "/pvc", "where the new project's volume is mounted")
	backupName := flags.String("backup", "", "the base backup to start from")
	bundle := flags.String("bundle", "", "the copy of the keys to take")
	timeout := flags.Duration("timeout", 30*time.Minute, "how long fetching the base backup may take")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, backup.FilePrivateKey)
	if err != nil {
		return err
	}
	if err := backup.FetchBase(ctx, backup.NewWALG(settings, *storage), *root, *backupName, *bundle, *timeout); err != nil {
		return err
	}
	log.Printf("base backup %s fetched", *backupName)
	return nil
}

func runRestoreFiles(ctx context.Context, args []string) error {
	flags, storage := storageFlags("restore-files", args)
	manifest := flags.String("manifest", "", "the manifest to take the files from")
	root := flags.String("root", "/pvc/storage-data", "where Storage keeps its files on the new volume")
	tenant := flags.String("tenant", "", "the name the new project's Storage files its objects under")
	timeout := flags.Duration("timeout", 30*time.Minute, "how long fetching one file may take")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *manifest == "" || *tenant == "" {
		return fmt.Errorf("restore-files needs --manifest and --tenant")
	}
	settings, err := backup.ReadSettings(settingsDir, backup.FilePrivateKey)
	if err != nil {
		return err
	}
	keys, err := backup.ReadKeyRing(settings.KeyPath)
	if err != nil {
		return err
	}
	tree, err := backup.RestoreFiles(ctx, backup.NewWALG(settings, *storage), keys, *manifest, *root, *tenant, *timeout)
	if err != nil {
		return err
	}
	var size int64
	for _, file := range tree.Files {
		size += file.Size
	}
	log.Printf("%s%d files, %d bytes, from %s", backup.FilesRestoredLine, len(tree.Files), size, *manifest)
	return nil
}

func runRestoreServe(ctx context.Context, args []string) error {
	flags, storage := storageFlags("restore-serve", args)
	pgdata := flags.String("pgdata", "/var/lib/postgresql/data", "the restored cluster")
	platformRoot := flags.String("platform-root", "", "the platform database's volume, for a restore of it: marked restored once Postgres stops")
	fetchTimeout := flags.Duration("fetch-timeout", 5*time.Minute, "how long fetching one WAL segment may take")
	deadline := flags.Duration("deadline", 6*time.Hour, "how long the whole recovery may take")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, backup.FilePrivateKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *deadline)
	defer cancel()
	work, err := os.MkdirTemp("", "wal")
	if err != nil {
		return err
	}
	server := &backup.WALServer{WALG: backup.NewWALG(settings, *storage), FetchTimeout: *fetchTimeout, Logger: log.Default()}
	if err := server.Load(ctx, work); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", backup.ServePort))
	if err != nil {
		return err
	}
	go func() { _ = http.Serve(listener, server) }()
	defer listener.Close()
	if *platformRoot == "" {
		return backup.WaitForPromotion(ctx, *pgdata, backup.RestoreDSN, log.Default())
	}
	if err := backup.WaitForPromotion(ctx, *pgdata, backup.PlatformDSN, log.Default()); err != nil {
		return err
	}
	return backup.MarkRestored(*platformRoot)
}

func runPlatformDump(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("platform-dump", flag.ContinueOnError)
	file := flags.String("file", "/work/platform.dump", "the pg_dump -Fc file")
	record := flags.String("install-record", "", "install.sh's record of the install, uploaded next to the dump when it is there")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
	if err != nil {
		return err
	}
	walg := backup.NewWALG(settings, backup.PlatformPath(settings.Prefix))
	name, err := backup.UploadPlatformDump(ctx, walg, settings.KeyPath, *file, time.Now())
	if err != nil {
		return err
	}
	log.Printf("platform database dumped to %s/%s", backup.PlatformPath(settings.Prefix), name)
	if *record == "" {
		return nil
	}
	// An install from before the record was published has none to mount.
	if _, err := os.Stat(*record); errors.Is(err, os.ErrNotExist) {
		log.Printf("no install record at %s: only the dump was uploaded", *record)
		return nil
	}
	name, err = backup.UploadInstallRecord(ctx, walg, *record)
	if err != nil {
		return err
	}
	log.Printf("install record written to %s/%s", backup.PlatformPath(settings.Prefix), name)
	return nil
}

func runPlatformSidecar(ctx context.Context) error {
	settings, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
	if err != nil {
		return err
	}
	// The archive is the database's own, so its identity comes first; the spool
	// keeps what Postgres closes meanwhile.
	id, err := backup.DatabaseID(ctx, backup.PlatformDSN)
	if err != nil {
		return err
	}
	walg := backup.WALG{Binary: "wal-g", Env: settings.PlatformEnv(backup.PlatformArchivePath(settings.Prefix, id))}
	walg.Reload = func() ([]string, error) {
		current, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
		if err != nil {
			return nil, err
		}
		return current.PlatformEnv(backup.PlatformArchivePath(current.Prefix, id)), nil
	}
	sidecar := &backup.Sidecar{
		WALG:    walg,
		Ref:     "platform",
		Spool:   "/var/lib/postgresql/" + backup.SpoolDir,
		PGData:  "/var/lib/postgresql/data",
		KeyFile: settings.KeyPath,
		DSN:     backup.PlatformDSN,
		Logger:  log.Default(),
	}
	log.Printf("backing up the platform database to %s", backup.PlatformArchivePath(settings.Prefix, id))
	return sidecar.Run(ctx)
}

func runPlatformPrepare(args []string) error {
	flags := flag.NewFlagSet("platform-prepare", flag.ContinueOnError)
	root := flags.String("root", "/pvc", "where the platform database's volume is mounted")
	restore := flags.Bool("restore", false, "make the empty folders a restore recovers into, instead of starting the database")
	copySelf := flags.String("copy-self", "", "copy this binary here, for the restore_command")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *restore {
		if err := backup.PreparePlatformRestore(*root); err != nil {
			return err
		}
		if *copySelf != "" {
			return backup.CopySelf(*copySelf)
		}
		return nil
	}
	swapped, err := backup.PreparePlatform(*root)
	if swapped {
		log.Printf("the restored database is in place; the one it replaced is in %s%s", backup.PlatformDataDir, backup.ReplacedSuffix)
	}
	return err
}

func runPlatformPlan(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("platform-plan", flag.ContinueOnError)
	targetValue := flags.String("target", "latest", "latest, or an RFC 3339 time")
	from := flags.String("from", "", "the system identifier of the database whose archive to restore")
	current := flags.String("current", "", "the system identifier of the database running now")
	if err := flags.Parse(args); err != nil {
		return err
	}
	target, err := backup.ParseTarget(*targetValue)
	if err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, "")
	if err != nil {
		return err
	}
	archives, err := backup.ListPlatformArchives(ctx, backup.NewWALG(settings, backup.PlatformPath(settings.Prefix)))
	if err != nil {
		return err
	}
	source, refusal := backup.ChooseArchive(archives, *from, *current)
	if refusal != "" {
		return errors.New(refusal)
	}
	storage := backup.PlatformArchivePath(settings.Prefix, source)
	plan, err := backup.MakePlatformPlan(ctx, backup.WALG{Binary: "wal-g", Env: settings.PlatformEnv(storage)}, target)
	if err != nil {
		return err
	}
	if plan.Refused() {
		return errors.New(plan.Refusal)
	}
	// One line each, for install.sh to read without a JSON parser.
	fmt.Printf("source=%s\nstorage=%s\nbackup=%s\nbackup_finished_at=%s\nthrough=%s\narchive_to=%s\n",
		source, storage, plan.Backup, plan.BackupFinishedAt.Format(time.RFC3339), plan.Through, plan.ArchiveTo.Format(time.RFC3339))
	return nil
}

func runPlatformFetch(ctx context.Context, args []string) error {
	flags, storage := storageFlags("platform-fetch", args)
	data := flags.String("data", "/pvc/"+backup.RestoringDataDir, "the empty folder to recover into")
	backupName := flags.String("backup", "", "the base backup to start from")
	timeout := flags.Duration("timeout", 30*time.Minute, "how long fetching the base backup may take")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, backup.FilePrivateKey)
	if err != nil {
		return err
	}
	walg := backup.WALG{Binary: "wal-g", Env: settings.PlatformEnv(*storage)}
	if err := backup.FetchData(ctx, walg, *data, *backupName, *timeout); err != nil {
		return err
	}
	log.Printf("base backup %s fetched", *backupName)
	return nil
}

func runClaimPrefix(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("claim-prefix", flag.ContinueOnError)
	id := flags.String("id", "", "this install's id")
	fresh := flags.Bool("fresh", false, "this is a new install, not one already running")
	takeOver := flags.Bool("take-over", false, "make the prefix this install's even when another install's backups are there")
	if err := flags.Parse(args); err != nil {
		return err
	}
	settings, err := backup.ReadSettings(settingsDir, "")
	if err != nil {
		return err
	}
	claim, err := backup.ClaimPrefix(ctx, backup.NewWALG(settings, backup.PlatformPath(settings.Prefix)), *id, *fresh, *takeOver)
	if err != nil {
		return err
	}
	if claim.Refusal != "" {
		return errors.New(claim.Refusal)
	}
	switch {
	case claim.Write && claim.Recorded != "" && claim.Recorded != *id:
		log.Printf("CLAIMED %s/, taken over from the install %s", settings.Prefix, claim.Recorded)
	case claim.Write:
		log.Printf("CLAIMED %s/ for this install", settings.Prefix)
	default:
		log.Printf("CLAIMED %s/ already", settings.Prefix)
	}
	return nil
}

// runWALG runs wal-g by hand with the sidecar's settings, on the project's
// objects or, with --platform first, on the platform's dumps.
func runWALG(args []string) error {
	settings, err := backup.ReadSettings(settingsDir, backup.FilePublicKey)
	if err != nil {
		return err
	}
	generation, err := backup.ParseGeneration(os.Getenv(backup.GenerationEnv))
	if err != nil {
		return err
	}
	path := backup.ArchivePath(settings.Prefix, os.Getenv("SIBILLA_PROJECT_REF"), generation)
	if len(args) > 0 && args[0] == "--platform" {
		path, args = backup.PlatformPath(settings.Prefix), args[1:]
	} else if os.Getenv("SIBILLA_PROJECT_REF") == "" {
		return fmt.Errorf("SIBILLA_PROJECT_REF is empty: run this in a project's backup sidecar, or pass --platform")
	}
	binary, err := exec.LookPath("wal-g")
	if err != nil {
		return err
	}
	env := append(os.Environ(), settings.Env(path)...)
	return syscall.Exec(binary, append([]string{"wal-g"}, args...), env)
}
