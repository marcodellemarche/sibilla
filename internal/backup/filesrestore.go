package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// FilesRestoredLine starts the line the files' restore pod prints once every
// file is back; the admin command prints what follows it.
const FilesRestoredLine = "FILES RESTORED "

// FilesPlan is the manifest a restore takes the Storage files from, with what
// it says in clear.
type FilesPlan struct {
	Manifest string    `json:"manifest"`
	TakenAt  time.Time `json:"taken_at"`
	Key      string    `json:"key"`
	Files    int       `json:"files"`
	Bytes    int64     `json:"bytes"`
}

// planFiles picks the manifest of a restore to target, or none when the
// archive has no manifest at all.
func planFiles(ctx context.Context, walg WALG, target Target) (*FilesPlan, error) {
	manifests, err := walg.ListObjects(ctx, ManifestsFolder)
	if err != nil {
		return nil, err
	}
	name, ok := chooseByTime(manifests, target)
	if !ok {
		return nil, nil
	}
	manifest, err := readManifest(ctx, walg, name)
	if err != nil {
		return nil, err
	}
	return &FilesPlan{Manifest: name, TakenAt: manifest.TakenAt, Key: manifest.Key, Files: manifest.Files, Bytes: manifest.Bytes}, nil
}

func readManifest(ctx context.Context, walg WALG, name string) (Manifest, error) {
	result, err := walg.Run(ctx, 5*time.Minute, nil, nil, "st", "cat", ManifestsFolder+name)
	if err != nil {
		return Manifest{}, err
	}
	var manifest Manifest
	if err := json.Unmarshal(result.Stdout, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("backup: read the manifest %s: %w", name, err)
	}
	return manifest, nil
}

// RestoreFiles writes the tree of a manifest under root, which must be empty,
// each file from its object and checked against its digest, with its mode,
// time and attributes. The source's tenant becomes tenant in every path.
func RestoreFiles(ctx context.Context, walg WALG, keys openpgp.EntityList, name, root, tenant string, timeout time.Duration) (FileTree, error) {
	manifest, err := readManifest(ctx, walg, name)
	if err != nil {
		return FileTree{}, err
	}
	tree, err := OpenManifest(manifest, keys)
	if err != nil {
		return FileTree{}, err
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) > 0 {
		return FileTree{}, fmt.Errorf("%s already holds files", root)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return FileTree{}, err
	}
	for _, file := range tree.Files {
		path := filepath.Join(root, filepath.Clean("/"+RewriteTenant(file.Path, tree.Tenant, tenant)))
		if err := restoreFile(ctx, walg, keys, file, ObjectName(file.SHA256, manifest.Key), path, timeout); err != nil {
			return FileTree{}, fmt.Errorf("restore %s: %w", file.Path, err)
		}
	}
	return tree, nil
}

func restoreFile(ctx context.Context, walg WALG, keys openpgp.EntityList, file FileEntry, object, path string, timeout time.Duration) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	partial := path + ".sibilla-partial"
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = fetchDecrypted(ctx, walg, keys, ObjectsFolder+object, io.MultiWriter(out, hash), timeout)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
		err = fmt.Errorf("the object %s does not hold the file's content", object)
	}
	if err == nil {
		err = setXattrs(partial, file.Xattrs)
	}
	if err == nil {
		err = os.Chmod(partial, file.Mode)
	}
	if err == nil {
		err = os.Chtimes(partial, file.Modified, file.Modified)
	}
	if err == nil {
		err = os.Rename(partial, path)
	}
	if err != nil {
		_ = os.Remove(partial)
	}
	return err
}

// fetchDecrypted streams an object out of the bucket and decrypts it into w.
func fetchDecrypted(ctx context.Context, walg WALG, keys openpgp.EntityList, object string, w io.Writer, timeout time.Duration) error {
	reader, writer := io.Pipe()
	fetched := make(chan error, 1)
	go func() {
		err := walg.Stream(ctx, timeout, writer, "st", "cat", object)
		writer.CloseWithError(err)
		fetched <- err
	}()
	err := DecryptStream(w, keys, reader)
	reader.CloseWithError(errors.New("backup: the decryption stopped"))
	fetchErr := <-fetched
	if err != nil {
		return err
	}
	return fetchErr
}
