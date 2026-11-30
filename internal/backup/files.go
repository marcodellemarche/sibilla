package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// A backend's Storage files sit next to its database archive: each file's
// content once per key under objects/, and under manifests/ the trees that say
// which content was at which path when.
const (
	FilesFolder     = "storage/"
	ObjectsFolder   = FilesFolder + "objects/"
	ManifestsFolder = FilesFolder + "manifests/"
)

// TenantEnv names the Storage sidecar's variable with the name Storage files
// its objects under (its bucket and its tenant), which a restore rewrites.
const TenantEnv = "SIBILLA_STORAGE_TENANT"

// FileEntry is one file of the Storage volume, its path relative to the root.
type FileEntry struct {
	Path     string      `json:"path"`
	Size     int64       `json:"size"`
	SHA256   string      `json:"sha256"`
	Mode     fs.FileMode `json:"mode"`
	Modified time.Time   `json:"modified"`
	// Xattrs are the file's user.* extended attributes: Storage keeps an
	// object's content type, cache control and encoding there.
	Xattrs map[string][]byte `json:"xattrs,omitempty"`
}

// FileTree is the volume at one moment.
type FileTree struct {
	Ref    string      `json:"ref"`
	Tenant string      `json:"tenant"`
	Files  []FileEntry `json:"files"`
}

// Manifest is what the bucket holds for one tree: the time, the key, the
// totals and the objects in clear, for the retention and a restore's plan, and
// the tree itself encrypted, since paths name the owner's files.
type Manifest struct {
	TakenAt time.Time `json:"taken_at"`
	Key     string    `json:"key"`
	Files   int       `json:"files"`
	Bytes   int64     `json:"bytes"`
	Objects []string  `json:"objects"`
	Sealed  []byte    `json:"sealed"`
}

// ObjectName is a file's object: its content and the full fingerprint of the
// key it is encrypted with, so a new key sends every file once more and a
// restore never needs two private keys.
func ObjectName(digest, key string) string { return digest + "-" + key }

// ManifestName is the object name of a manifest taken at a time.
func ManifestName(at time.Time, data []byte) string {
	sum := sha256.Sum256(data)
	return at.UTC().Format(bundleStamp) + "-" + hex.EncodeToString(sum[:])[:12] + ".json"
}

// Digest is what tells two trees encrypted with the same key apart.
func (t FileTree) Digest(key string) string {
	data, _ := json.Marshal(struct {
		Key   string      `json:"key"`
		Files []FileEntry `json:"files"`
	}{key, t.Files})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SealManifest encrypts the tree to the armored public key in publicKey, whose
// fingerprint is key.
func SealManifest(tree FileTree, publicKey, key string, at time.Time) (Manifest, error) {
	data, err := json.Marshal(tree)
	if err != nil {
		return Manifest{}, err
	}
	sealed, err := encryptBinary(publicKey, data)
	if err != nil {
		return Manifest{}, err
	}
	manifest := Manifest{TakenAt: at.UTC(), Key: key, Files: len(tree.Files), Sealed: sealed}
	seen := map[string]bool{}
	for _, file := range tree.Files {
		manifest.Bytes += file.Size
		name := ObjectName(file.SHA256, key)
		if !seen[name] {
			seen[name] = true
			manifest.Objects = append(manifest.Objects, name)
		}
	}
	sort.Strings(manifest.Objects)
	return manifest, nil
}

// OpenManifest decrypts a manifest's tree with the private keys.
func OpenManifest(manifest Manifest, keys openpgp.EntityList) (FileTree, error) {
	message, err := openpgp.ReadMessage(bytes.NewReader(manifest.Sealed), keys, nil, nil)
	if err != nil {
		return FileTree{}, fmt.Errorf("backup: decrypt the manifest (is this the install's private key?): %w", err)
	}
	data, err := io.ReadAll(message.UnverifiedBody)
	if err != nil {
		return FileTree{}, fmt.Errorf("backup: decrypt the manifest: %w", err)
	}
	var tree FileTree
	if err := json.Unmarshal(data, &tree); err != nil {
		return FileTree{}, fmt.Errorf("backup: read the manifest: %w", err)
	}
	return tree, nil
}

// EncryptStream encrypts what r gives to the public keys, as a binary literal
// packet, so any OpenPGP tool gives back the same bytes.
func EncryptStream(w io.Writer, keys openpgp.EntityList, r io.Reader) error {
	writer, err := openpgp.Encrypt(w, keys, nil, &openpgp.FileHints{IsBinary: true}, nil)
	if err != nil {
		return err
	}
	if _, err := io.Copy(writer, r); err != nil {
		return err
	}
	return writer.Close()
}

// DecryptStream writes the plaintext of the message r gives to w. Reading the
// message to its end checks its integrity.
func DecryptStream(w io.Writer, keys openpgp.EntityList, r io.Reader) error {
	message, err := openpgp.ReadMessage(r, keys, nil, nil)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, message.UnverifiedBody)
	return err
}

// ReadKeyRing reads an armored key file.
func ReadKeyRing(path string) (openpgp.EntityList, error) {
	armored, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armored))
	if err != nil {
		return nil, fmt.Errorf("backup: read the key %s: %w", path, err)
	}
	return keys, nil
}

// unreferenced is every object no kept manifest names and older than grace, so
// one uploaded a moment ago for a manifest not written yet stays.
func unreferenced(objects []Object, referenced map[string]bool, now time.Time, grace time.Duration) []string {
	var names []string
	for _, object := range objects {
		if !referenced[object.Name] && now.Sub(object.Modified) >= grace {
			names = append(names, object.Name)
		}
	}
	sort.Strings(names)
	return names
}

// RewriteTenant moves a path of the source's volume to the restored project's:
// Storage files an object under its bucket, then its tenant, both named after
// the project.
func RewriteTenant(path, from, to string) string {
	parts := strings.Split(path, "/")
	for i := 0; i < len(parts) && i < 2; i++ {
		if parts[i] == from {
			parts[i] = to
		}
	}
	return strings.Join(parts, "/")
}

// Multipart parts wait under multiparts/; a resumable upload grows in place,
// with "<file>.json" next to it giving the size it will have.
const (
	multipartsDir = "multiparts"
	tusInfoSuffix = ".json"
)

// Scanner walks the Storage volume, keeping each file's digest from one scan
// to the next so an unchanged file is read once.
type Scanner struct {
	Root string
	// Settle is how long a file must go unchanged before it is taken: Storage
	// copies an object straight into place, so a young file may be half one.
	Settle time.Duration
	now    func() time.Time
	known  map[string]scannedFile
}

type scannedFile struct {
	stat   fileStat
	digest string
	xattrs map[string][]byte
}

// ScanResult is the settled files, sorted by path, and how many are still
// being written.
type ScanResult struct {
	Files   []FileEntry
	Pending int
}

// ErrChanged is a file that changed while it was read.
var ErrChanged = errors.New("backup: the file changed while it was read")

// Scan walks the volume once. A file it cannot read is an error, and the scan
// goes on with the others.
func (s *Scanner) Scan() (ScanResult, []error) {
	if s.now == nil {
		s.now = time.Now
	}
	if s.known == nil {
		s.known = map[string]scannedFile{}
	}
	var result ScanResult
	var problems []error
	paths := map[string]fileStat{}
	err := filepath.WalkDir(s.Root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			problems = append(problems, err)
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		relative, _ := filepath.Rel(s.Root, path)
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			if relative == multipartsDir {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || isStaged(entry.Name()) {
			return nil
		}
		stat, err := statFile(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				problems = append(problems, err)
			}
			return nil
		}
		paths[relative] = stat
		return nil
	})
	if err != nil {
		problems = append(problems, err)
	}

	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Strings(names)
	now := s.now()
	seen := map[string]bool{}
	for _, name := range names {
		stat := paths[name]
		if base, ok := strings.CutSuffix(name, tusInfoSuffix); ok {
			if _, upload := paths[base]; upload {
				continue
			}
		}
		if _, ok := paths[name+tusInfoSuffix]; ok && !s.uploadComplete(name, stat) {
			result.Pending++
			continue
		}
		if now.Sub(stat.changed()) < s.Settle {
			result.Pending++
			continue
		}
		known, ok := s.known[name]
		if !ok || known.stat != stat {
			read, err := s.read(name, stat)
			if errors.Is(err, ErrChanged) || errors.Is(err, fs.ErrNotExist) {
				result.Pending++
				continue
			}
			if err != nil {
				problems = append(problems, err)
				continue
			}
			known = read
			s.known[name] = known
		}
		seen[name] = true
		result.Files = append(result.Files, FileEntry{
			Path: name, Size: stat.size, SHA256: known.digest, Mode: stat.mode, Modified: stat.modified.UTC(), Xattrs: known.xattrs,
		})
	}
	for name := range s.known {
		if !seen[name] {
			delete(s.known, name)
		}
	}
	return result, problems
}

// isStaged is a file Storage is still writing under a hidden name.
func isStaged(name string) bool {
	return strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp")
}

// uploadComplete reads a resumable upload's info file: the upload is complete
// once the file has the size the info file announces.
func (s *Scanner) uploadComplete(name string, stat fileStat) bool {
	data, err := os.ReadFile(filepath.Join(s.Root, filepath.FromSlash(name+tusInfoSuffix)))
	if err != nil {
		return false
	}
	var info struct {
		Size *int64 `json:"size"`
	}
	if json.Unmarshal(data, &info) != nil || info.Size == nil {
		return false
	}
	return stat.size >= *info.Size
}

// read digests a file and reads its attributes, and says ErrChanged when the
// file is not the same after as before.
func (s *Scanner) read(name string, before fileStat) (scannedFile, error) {
	path := filepath.Join(s.Root, filepath.FromSlash(name))
	file, err := os.Open(path)
	if err != nil {
		return scannedFile{}, err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return scannedFile{}, fmt.Errorf("backup: read %s: %w", name, err)
	}
	xattrs, err := userXattrs(path)
	if err != nil {
		return scannedFile{}, fmt.Errorf("backup: read the attributes of %s: %w", name, err)
	}
	after, err := statFile(path)
	if err != nil {
		return scannedFile{}, err
	}
	if after != before {
		return scannedFile{}, ErrChanged
	}
	return scannedFile{stat: before, digest: hex.EncodeToString(hash.Sum(nil)), xattrs: xattrs}, nil
}

// fileStat is what says a file is the same as before.
type fileStat struct {
	inode    uint64
	size     int64
	mode     fs.FileMode
	modified time.Time
	// statusChanged moves with the content and with the attributes.
	statusChanged time.Time
}

func (f fileStat) changed() time.Time {
	if f.statusChanged.After(f.modified) {
		return f.statusChanged
	}
	return f.modified
}
