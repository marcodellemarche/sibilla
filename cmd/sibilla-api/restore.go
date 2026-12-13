package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sibilla/internal/backup"
	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// adminRestore restores a project's backups into a new project (decision 0024),
// or into its own ref with --into (decision 0028).
func adminRestore(args []string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runRestore(ctx, args, os.Stdin, os.Stdout, os.Stderr))
}

// restoreOptions is what the command takes.
type restoreOptions struct {
	source string
	// into is the source itself, restored into its own ref.
	into bool
	// generation is which of the source's backends to restore, 0 for its newest.
	generation   int
	target       backup.Target
	key          []byte
	org          string
	name         string
	prefix       string
	fetchTimeout time.Duration
	walTimeout   time.Duration
}

func parseRestore(args []string, stdin io.Reader, stderr io.Writer) (restoreOptions, error) {
	flags := flag.NewFlagSet("sibilla-api admin restore", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("project", "", "the ref of the project whose backups to restore")
	into := flags.String("into", "", "restore a project into its own ref, when its row is here and its stack is not")
	generation := flags.Int("generation", 0, "which of the project's backends to restore, its newest by default")
	to := flags.String("to", "", `the second to restore to, RFC 3339 (2026-11-27T10:00:05Z), or "latest"`)
	keyFile := flags.String("key", "", `the armored OpenPGP private key, or "-" to read it on stdin`)
	org := flags.String("org", "", "the organization the new project goes in, the source's by default")
	name := flags.String("name", "", `the new project's name, "<source name> (restored)" by default`)
	prefix := flags.String("prefix", "", "the backup prefix of the install the backups are from, this install's by default")
	fetchTimeout := flags.Duration("fetch-timeout", 30*time.Minute, "how long fetching the base backup may take")
	walTimeout := flags.Duration("wal-timeout", 5*time.Minute, "how long fetching one WAL segment may take")
	if err := flags.Parse(args); err != nil {
		return restoreOptions{}, err
	}
	if *into != "" {
		if *source != "" && *source != *into {
			return restoreOptions{}, errors.New("--into restores a project into its own ref: leave --project out")
		}
		if *org != "" || *name != "" {
			return restoreOptions{}, errors.New("--into keeps the project's organization and name: leave --org and --name out")
		}
		*source = *into
	}
	if engine.ValidateRef(*source) != nil || *to == "" || *keyFile == "" {
		return restoreOptions{}, errors.New("admin restore needs --project <ref> or --into <ref>, --to <time|latest> and --key <file|->")
	}
	if *generation < 0 {
		return restoreOptions{}, fmt.Errorf("--generation is %d: a backend's generation is 1 or more", *generation)
	}
	target, err := backup.ParseTarget(*to)
	if err != nil {
		return restoreOptions{}, err
	}
	var key []byte
	if *keyFile == "-" {
		key, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
	} else {
		key, err = os.ReadFile(*keyFile)
	}
	if err != nil {
		return restoreOptions{}, fmt.Errorf("read the private key: %w", err)
	}
	if err := backup.CheckPrivateKey(key); err != nil {
		return restoreOptions{}, err
	}
	return restoreOptions{
		source: *source, into: *into != "", generation: *generation, target: target, key: key, org: *org, name: *name, prefix: *prefix,
		fetchTimeout: *fetchTimeout, walTimeout: *walTimeout,
	}, nil
}

func runRestore(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, err := parseRestore(args, stdin, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "admin restore: %v\n", err)
		return 2
	}
	config, err := FromEnv()
	if err != nil {
		fmt.Fprintf(stderr, "admin restore: %v\n", err)
		return 2
	}
	if len(config.BackupSettings) == 0 {
		fmt.Fprintln(stderr, "admin restore: this install has no backup settings: run the install with the --backup options first")
		return 2
	}
	s, err := store.Open(ctx, config.DatabaseURL)
	if err != nil {
		fmt.Fprintf(stderr, "admin restore: %v\n", err)
		return 1
	}
	defer s.Close()
	eng, err := engine.New(engineConfig(config))
	if err != nil {
		fmt.Fprintf(stderr, "admin restore: %v\n", err)
		return 1
	}
	restorer := &restorer{store: s, engine: eng, out: stdout, prefix: strings.TrimSpace(string(config.BackupSettings[backup.FilePrefix]))}
	if err := restorer.run(ctx, options); err != nil {
		fmt.Fprintf(stderr, "admin restore: %v\n", err)
		return 1
	}
	return 0
}

type restorer struct {
	store  *store.Store
	engine *engine.Engine
	out    io.Writer
	prefix string
}

func (r *restorer) say(format string, args ...any) { fmt.Fprintf(r.out, format+"\n", args...) }

// run does the restore in the order that keeps a refusal cheap: the plan comes
// before anything of the project exists, and a failure removes what was made.
func (r *restorer) run(ctx context.Context, options restoreOptions) error {
	if options.into {
		return r.runInto(ctx, options)
	}
	organization, name, generation, err := r.destination(ctx, options)
	if err != nil {
		return err
	}
	ref, err := r.newRef(ctx)
	if err != nil {
		return err
	}
	request := r.request(options, generation)
	r.say("restoring backend %d of %s to %s from %s", generation, options.source, options.target, request.SourcePath)
	if err := r.recover(ctx, ref, options, request); err != nil {
		r.abandon(ref)
		return err
	}

	token, digest, err := store.NewSyncToken()
	if err != nil {
		r.abandon(ref)
		return err
	}
	auth := engineAuth(defaultAuthSettings(store.ProjectAuthSettings{}, r.engine.PublicURL(ref), r.engine.SiteURL(ref)), name)
	createCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := r.engine.Create(createCtx, ref, engine.CreateParams{SyncToken: token, Auth: auth, Restored: true, Generation: 1}); err != nil {
		r.abandon(ref)
		return err
	}
	project, err := r.store.CreateProject(ctx, store.SystemActor, store.CreateProjectParams{
		OrganizationID: organization.ID, Name: name, Region: "local", Ref: ref,
		RestoredFrom: options.source + " at " + options.target.String(),
	})
	if err != nil {
		r.abandon(ref)
		return err
	}
	if _, err := r.store.EnsureSyncToken(ctx, ref, digest); err != nil {
		return err
	}
	if err := r.waitHealthy(ctx, ref); err != nil {
		return err
	}
	r.say("restored into a new project:")
	r.say("  name: %s", project.Name)
	r.say("  ref: %s", ref)
	r.say("  url: %s", r.engine.PublicURL(ref))
	r.say("  organization: %s", organization.Slug)
	r.say("  it answers with the keys of %s; its site and its functions are deployed again with the CLI", options.source)
	return nil
}

// runInto rebuilds the backend of a project whose row is here and whose stack
// is not, in its own ref, as its next backend: its site, functions, domains,
// app, auth settings and mail are the row's and stay.
func (r *restorer) runInto(ctx context.Context, options restoreOptions) error {
	ref := options.source
	project, err := r.store.ProjectByRef(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%s is not a project of this install: restore the platform database first, or restore it into a new project with --project", ref)
	}
	if err != nil {
		return err
	}
	present, err := r.engine.StackPresent(ctx, ref)
	if err != nil {
		return err
	}
	if refusal := intoRefusal(project, present); refusal != "" {
		return errors.New(refusal)
	}
	source := options.generation
	if source == 0 {
		source = project.BackendGeneration
	}
	next := max(project.BackendGeneration, source) + 1

	putBack := func() {}
	if project.Status == store.ProjectNoBackend {
		if _, err := r.store.AwaitRestore(ctx, ref); err != nil {
			return err
		}
		putBack = func() {
			if _, err := r.store.CancelAwaitRestore(context.WithoutCancel(ctx), ref); err != nil {
				r.say("  could not put %s back without a backend: %v", ref, err)
			}
		}
	}
	fail := func(err error) error {
		r.abandon(ref)
		putBack()
		return err
	}

	request := r.request(options, source)
	r.say("restoring backend %d of %s into its own ref, as its backend %d, to %s from %s", source, ref, next, options.target, request.SourcePath)
	if err := r.recover(ctx, ref, options, request); err != nil {
		return fail(err)
	}
	token, digest, err := store.NewSyncToken()
	if err != nil {
		return fail(err)
	}
	auth, err := installAuth(ctx, storeBackend{r.store}, r.engine, ref)
	if err != nil {
		return fail(err)
	}
	createCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := r.engine.Create(createCtx, ref, engine.CreateParams{SyncToken: token, Auth: auth, Restored: true, Generation: next}); err != nil {
		return fail(err)
	}
	if _, err := r.store.FinishRestoreInto(ctx, ref, store.RestoreInto{
		Generation: next, From: fmt.Sprintf("%s backend %d at %s", ref, source, options.target), SyncTokenDigest: digest,
	}); err != nil {
		return fail(err)
	}
	if err := r.waitHealthy(ctx, ref); err != nil {
		return err
	}
	r.say("restored into its own ref:")
	r.say("  name: %s", project.Name)
	r.say("  ref: %s", ref)
	r.say("  url: %s", r.engine.PublicURL(ref))
	r.say("  backend: %d, backed up to %s", next, backup.ArchivePath(r.prefixFor(options), ref, next))
	r.say("  it answers with its own keys; its site, functions, domains, app, sign-in addresses and mail are the ones it had")
	return nil
}

// intoRefusal says why a restore cannot go into a project's own ref, or "".
func intoRefusal(project store.Project, stackPresent bool) string {
	switch {
	case project.Status != store.ProjectAwaitingRestore && project.Status != store.ProjectNoBackend:
		return fmt.Sprintf("%s is %s: a restore goes into the ref of a project awaiting one or without a backend; restore it into a new project with --project instead",
			project.Ref, project.Status)
	case project.BackendGeneration == 0:
		return fmt.Sprintf("%s never had a backend, so it has no backups", project.Ref)
	case stackPresent:
		return fmt.Sprintf("%s has a stack in the cluster (the namespace %s): a restore into its ref needs it gone", project.Ref, project.Ref)
	}
	return ""
}

func (r *restorer) prefixFor(options restoreOptions) string {
	if options.prefix != "" {
		return options.prefix
	}
	return r.prefix
}

// request is the engine's restore of one backend of the source.
func (r *restorer) request(options restoreOptions, generation int) engine.RestoreRequest {
	return engine.RestoreRequest{
		SourcePath: backup.ArchivePath(r.prefixFor(options), options.source, generation), Target: options.target,
		PrivateKey: options.key, FetchTimeout: options.fetchTimeout, WALTimeout: options.walTimeout,
	}
}

// recover fills ref's namespace with the backend the request names: the plan,
// which refuses before any data is fetched, then the keys, the Storage files
// and the database. The caller removes the namespace when it fails.
func (r *restorer) recover(ctx context.Context, ref string, options restoreOptions, request engine.RestoreRequest) error {
	nothing := "nothing was created"
	if options.into {
		nothing = "nothing was changed"
	}
	if err := r.engine.PrepareRestore(ctx, ref, request); err != nil {
		return err
	}
	plan, err := r.engine.RestorePlan(ctx, ref, request)
	if err != nil {
		return err
	}
	if plan.Refused() {
		return fmt.Errorf("refused, %s: %s (in %s)", nothing, plan.Refusal, request.SourcePath)
	}
	if refusal := keyRefusal(plan, options.key); refusal != "" {
		return fmt.Errorf("refused, %s: %s", nothing, refusal)
	}
	r.say("  base backup %s, finished at %s", plan.Backup, plan.BackupFinishedAt.Format(time.RFC3339))
	r.say("  WAL continuous from it to %s (uploaded at %s), checked with wal-g wal-verify", plan.Through, plan.ArchiveTo.Format(time.RFC3339))

	ciphertext, err := base64.StdEncoding.DecodeString(plan.BundleBytes)
	if err != nil {
		return fmt.Errorf("read the keys' copy: %w", err)
	}
	bundle, err := backup.DecryptBundle(options.key, ciphertext)
	if err != nil {
		return err
	}
	if bundle.Ref != options.source {
		return fmt.Errorf("the keys' copy %s belongs to %s, not %s", plan.Bundle, bundle.Ref, options.source)
	}
	r.say("  keys from %s", plan.Bundle)
	if err := r.engine.WriteRestoredSecrets(ctx, ref, bundle); err != nil {
		return err
	}
	// The files come first: the recovery removes the private key once it ends.
	files, err := r.engine.RestoreFiles(ctx, ref, plan, request)
	if err != nil {
		return err
	}
	r.say("  %s", filesLine(plan, files, options.target))
	replayed, err := r.engine.RestoreData(ctx, ref, plan, request)
	if err != nil {
		return err
	}
	r.say("  recovered; the last commit replayed is from %s", replayed)
	return nil
}

// destination is the organization and the name the new project gets, and the
// generation of the backend it comes from: the source's own when it is on this
// install, the options' otherwise. A source from another install is its first
// backend unless --generation says otherwise.
func (r *restorer) destination(ctx context.Context, options restoreOptions) (store.Organization, string, int, error) {
	name := options.name
	slug := options.org
	generation := options.generation
	source, err := r.store.ProjectByRef(ctx, options.source)
	switch {
	case err == nil:
		if generation == 0 {
			generation = source.BackendGeneration
		}
		if generation == 0 {
			return store.Organization{}, "", 0, fmt.Errorf("%s never had a backend, so it has no backups", options.source)
		}
		if name == "" {
			name = source.Name + " (restored)"
		}
		if slug == "" {
			organization, err := r.store.OrganizationByID(ctx, source.OrganizationID)
			return organization, name, generation, err
		}
	case !errors.Is(err, store.ErrNotFound):
		return store.Organization{}, "", 0, err
	case slug == "":
		return store.Organization{}, "", 0, fmt.Errorf("%s is not a project of this install: say which organization the restore goes in with --org <slug>", options.source)
	}
	if generation == 0 {
		generation = 1
	}
	if name == "" {
		name = options.source + " (restored)"
	}
	organization, err := r.store.OrganizationBySlugOrID(ctx, slug)
	if err != nil {
		return store.Organization{}, "", 0, fmt.Errorf("the organization %s: %w", slug, err)
	}
	return organization, name, generation, nil
}

func (r *restorer) newRef(ctx context.Context) (string, error) {
	for range 5 {
		ref, err := engine.NewRef()
		if err != nil {
			return "", err
		}
		if _, err := r.store.ProjectByRef(ctx, ref); errors.Is(err, store.ErrNotFound) {
			return ref, nil
		}
	}
	return "", errors.New("cannot draw a free ref")
}

// waitHealthy waits for the reconciler to mark the project healthy, which also
// records its sync token.
func (r *restorer) waitHealthy(ctx context.Context, ref string) error {
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		project, err := r.store.ProjectByRef(ctx, ref)
		if err == nil && project.Status == store.ProjectHealthy {
			return nil
		}
		if err == nil && project.Status == store.ProjectFailed {
			return fmt.Errorf("the restored project %s failed to come up", ref)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("the restored project %s is not healthy after 10 minutes", ref)
}

// abandon removes what a failed restore made, the private key's Secret with it.
func (r *restorer) abandon(ref string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := r.engine.AbandonRestore(ctx, ref); err != nil {
		r.say("  could not remove the namespace %s: %v", ref, err)
	}
}

// keyRefusal says why the private key cannot read the plan's base backup or
// its Storage files, or "" when it can or the backup does not say which key it
// is encrypted with.
func keyRefusal(plan backup.Plan, privateKey []byte) string {
	given, err := backup.Fingerprint(privateKey)
	if err != nil {
		return err.Error()
	}
	if plan.BackupKey != "" && given != plan.BackupKey {
		return fmt.Sprintf("the base backup %s is encrypted with the key %s, and the private key given is %s",
			plan.Backup, backup.ShortKey(plan.BackupKey), backup.ShortKey(given))
	}
	if plan.Files != nil && given != plan.Files.Key {
		return fmt.Sprintf("the Storage files of %s are encrypted with the key %s, and the private key given is %s",
			plan.Files.Manifest, backup.ShortKey(plan.Files.Key), backup.ShortKey(given))
	}
	return ""
}

// filesLine says where the Storage files came from, or that there were none.
func filesLine(plan backup.Plan, restored string, target backup.Target) string {
	if plan.Files == nil {
		return "no copy of the Storage files in the archive: the project comes back without them"
	}
	line := fmt.Sprintf("Storage files from the manifest %s, taken at %s: %s", plan.Files.Manifest, plan.Files.TakenAt.Format(time.RFC3339), restored)
	if !target.Latest && plan.Files.TakenAt.After(target.Time) {
		line += "; no manifest is older than the target, so the files are as of that later time"
	}
	return line
}
