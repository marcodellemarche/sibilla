package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// The Storage sidecar's pace: a scan every few seconds, a file taken once it
// went unchanged for a while, a changed tree written down at most once a
// minute, and the retention once an hour.
const (
	filesScanEvery  = 10 * time.Second
	filesSettle     = 5 * time.Second
	ManifestEvery   = time.Minute
	filesRetention  = time.Hour
	objectGrace     = time.Hour
	fileUploadLimit = 30 * time.Minute
)

// FilesSidecar runs next to Storage: it uploads every settled file of the
// volume it reads, encrypted, and writes a manifest of the tree when it changed.
type FilesSidecar struct {
	WALG   WALG
	Ref    string
	Tenant string
	Root   string
	// KeyFile is the mounted public key the files are encrypted with.
	KeyFile string
	Logger  *log.Logger

	now     func() time.Time
	scanner *Scanner
	// uploaded is every object known to be in the bucket.
	uploaded map[string]bool
	// written is the digest of the newest tree in a manifest, and when.
	written   string
	writtenAt time.Time
	// manifests caches the objects each manifest names: manifests never change.
	manifests     map[string][]string
	nextRetention time.Time

	mu     sync.Mutex
	status FilesStatus
}

// Status is the sidecar's current status, evaluated now.
func (s *FilesSidecar) Status() FilesStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Evaluate(s.now())
}

func (s *FilesSidecar) update(change func(*FilesStatus)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.status)
}

// Run scans until ctx ends.
func (s *FilesSidecar) Run(ctx context.Context) error {
	s.start()
	serveStatus(ctx, s.Logger, func() any { return s.Status() })
	for ctx.Err() == nil {
		s.pass(ctx)
		sleep(ctx, filesScanEvery)
	}
	return nil
}

func (s *FilesSidecar) start() {
	if s.now == nil {
		s.now = time.Now
	}
	s.scanner = &Scanner{Root: s.Root, Settle: filesSettle, now: func() time.Time { return s.now() }}
	s.manifests = map[string][]string{}
	s.update(func(st *FilesStatus) { st.StartedAt = s.now().UTC() })
}

// pass scans once, uploads what is new, writes a manifest when the tree
// changed and runs the retention when it is due.
func (s *FilesSidecar) pass(ctx context.Context) {
	var problems []error
	defer func() { s.recordProblems(problems) }()

	if s.uploaded == nil {
		objects, err := s.WALG.ListObjects(ctx, ObjectsFolder)
		if err != nil {
			problems = append(problems, fmt.Errorf("list the files in the bucket: %w", err))
			return
		}
		s.uploaded = map[string]bool{}
		for _, object := range objects {
			s.uploaded[object.Name] = true
		}
	}
	key, err := FileFingerprint(s.KeyFile)
	if err != nil {
		problems = append(problems, fmt.Errorf("read the public key: %w", err))
		return
	}
	keys, err := ReadKeyRing(s.KeyFile)
	if err != nil {
		problems = append(problems, err)
		return
	}

	scan, scanProblems := s.scanner.Scan()
	problems = append(problems, scanProblems...)
	tree := FileTree{Ref: s.Ref, Tenant: s.Tenant}
	pending := scan.Pending
	uploadFailed := false
	for _, file := range scan.Files {
		name := ObjectName(file.SHA256, key)
		if !s.uploaded[name] {
			err := s.upload(ctx, file, name, keys)
			if errors.Is(err, ErrChanged) {
				pending++
				continue
			}
			if err != nil {
				problems = append(problems, err)
				uploadFailed = true
				continue
			}
			s.uploaded[name] = true
		}
		tree.Files = append(tree.Files, file)
	}
	now := s.now().UTC()
	s.update(func(st *FilesStatus) { st.CheckedAt, st.Pending, st.Key = &now, pending, key })

	// A failed upload is S3 away, most often: the newest manifest stays the
	// last whole tree rather than one with a file missing.
	digest := tree.Digest(key)
	if !uploadFailed && digest != s.written && now.Sub(s.writtenAt) >= ManifestEvery {
		if err := s.writeManifest(ctx, tree, key, digest, now); err != nil {
			problems = append(problems, err)
			return
		}
	}
	if s.written != "" && !now.Before(s.nextRetention) {
		if err := s.applyRetention(ctx, now); err != nil {
			problems = append(problems, fmt.Errorf("retention: %w", err))
			return
		}
		s.nextRetention = now.Add(filesRetention)
	}
}

func (s *FilesSidecar) recordProblems(problems []error) {
	now := s.now().UTC()
	s.update(func(st *FilesStatus) {
		if len(problems) == 0 {
			st.LastError, st.FailingSince = "", nil
			return
		}
		message := problems[0].Error()
		if len(problems) > 1 {
			message += fmt.Sprintf(" (and %d more)", len(problems)-1)
		}
		if st.FailingSince == nil {
			st.FailingSince = &now
			s.Logger.Printf("Storage files: %s", message)
		}
		st.LastError = message
	})
}

// upload sends one file under its object name, encrypted as it is read. The
// bytes are digested on the way: an object whose content is not its name is
// removed, so a file that changed under the upload is never kept as final.
func (s *FilesSidecar) upload(ctx context.Context, file FileEntry, name string, keys openpgp.EntityList) error {
	source, err := os.Open(filepath.Join(s.Root, filepath.FromSlash(file.Path)))
	if errors.Is(err, os.ErrNotExist) {
		return ErrChanged
	}
	if err != nil {
		return err
	}
	defer source.Close()
	hash := sha256.New()
	reader, writer := io.Pipe()
	encrypted := make(chan error, 1)
	go func() {
		err := EncryptStream(writer, keys, io.TeeReader(source, hash))
		writer.CloseWithError(err)
		encrypted <- err
	}()
	_, err = s.WALG.Run(ctx, fileUploadLimit, reader, nil, "st", "put", "--no-compress", "--no-encrypt", "--force", "--read-stdin", ObjectsFolder+name)
	reader.CloseWithError(io.ErrClosedPipe)
	if encryptErr := <-encrypted; err == nil && encryptErr != nil {
		err = encryptErr
	}
	if err != nil {
		return fmt.Errorf("upload %s: %w", file.Path, err)
	}
	if hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
		if _, err := s.WALG.Run(ctx, 5*time.Minute, nil, nil, "st", "rm", ObjectsFolder+name); err != nil {
			return fmt.Errorf("remove %s, uploaded while %s changed: %w", name, file.Path, err)
		}
		return ErrChanged
	}
	return nil
}

func (s *FilesSidecar) writeManifest(ctx context.Context, tree FileTree, key, digest string, at time.Time) error {
	manifest, err := SealManifest(tree, s.KeyFile, key, at)
	if err != nil {
		return fmt.Errorf("seal the manifest: %w", err)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	name := ManifestName(at, data)
	if _, err := s.WALG.Run(ctx, 5*time.Minute, bytes.NewReader(data), nil, "st", "put", "--no-compress", "--no-encrypt", "--read-stdin", ManifestsFolder+name); err != nil {
		return fmt.Errorf("upload the manifest: %w", err)
	}
	s.manifests[name] = manifest.Objects
	s.written, s.writtenAt = digest, at
	s.update(func(st *FilesStatus) {
		st.Manifest, st.ManifestAt, st.Files, st.Bytes = name, &at, manifest.Files, manifest.Bytes
	})
	return nil
}

// applyRetention deletes the manifests no restore inside the window needs,
// then every object none of the remaining manifests names.
func (s *FilesSidecar) applyRetention(ctx context.Context, now time.Time) error {
	listed, err := s.WALG.ListObjects(ctx, ManifestsFolder)
	if err != nil {
		return err
	}
	expired := map[string]bool{}
	for _, name := range expiredBefore(listed, RetentionCutoff(now)) {
		if _, err := s.WALG.Run(ctx, 5*time.Minute, nil, nil, "st", "rm", ManifestsFolder+name); err != nil {
			return err
		}
		expired[name] = true
		delete(s.manifests, name)
	}
	referenced := map[string]bool{}
	for _, manifest := range listed {
		if expired[manifest.Name] {
			continue
		}
		objects, err := s.manifestObjects(ctx, manifest.Name)
		if err != nil {
			return err
		}
		for _, object := range objects {
			referenced[object] = true
		}
	}
	objects, err := s.WALG.ListObjects(ctx, ObjectsFolder)
	if err != nil {
		return err
	}
	for _, name := range unreferenced(objects, referenced, now, objectGrace) {
		if _, err := s.WALG.Run(ctx, 5*time.Minute, nil, nil, "st", "rm", ObjectsFolder+name); err != nil {
			return err
		}
		delete(s.uploaded, name)
	}
	return nil
}

func (s *FilesSidecar) manifestObjects(ctx context.Context, name string) ([]string, error) {
	if objects, ok := s.manifests[name]; ok {
		return objects, nil
	}
	result, err := s.WALG.Run(ctx, 5*time.Minute, nil, nil, "st", "cat", ManifestsFolder+name)
	if err != nil {
		return nil, err
	}
	var manifest Manifest
	if err := json.Unmarshal(result.Stdout, &manifest); err != nil {
		return nil, fmt.Errorf("read the manifest %s: %w", name, err)
	}
	s.manifests[name] = manifest.Objects
	return manifest.Objects, nil
}
