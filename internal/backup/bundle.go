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

// BundleFolder holds the copies of a project's keys, next to WAL-G's folders.
const BundleFolder = "sibilla/bundles/"

const bundleStamp = "20060102T150405Z"

// Bundle is what a project needs besides its rows to answer with the same keys:
// the operator's Secrets, the function secrets and /etc/postgresql-custom,
// whose pgsodium_root.key decrypts Vault.
type Bundle struct {
	Ref     string                       `json:"ref"`
	Secrets map[string]map[string][]byte `json:"secrets"`
	Custom  map[string]CustomFile        `json:"custom"`
}

// FenceFile is the file of /etc/postgresql-custom that keeps a database from
// writing while its backend is removed (internal/engine/fence.go). No bundle
// carries it and no restore writes it, so a restored project never starts
// fenced.
const FenceFile = "conf.d/zz-sibilla-fence.conf"

// CustomFile is one file of /etc/postgresql-custom.
type CustomFile struct {
	Mode fs.FileMode `json:"mode"`
	Data []byte      `json:"data"`
}

// The Secrets a bundle carries, by the name the sidecar mounts them under.
const (
	BundleJWT       = "jwt"
	BundleKeys      = "keys"
	BundleDatabase  = "postgres-auth"
	BundleFunctions = "functions"
)

// RequiredSecrets are the ones without which a restored project would answer
// with other keys or not decrypt its own data.
var RequiredSecrets = []string{BundleJWT, BundleKeys, BundleDatabase}

// CollectBundle reads the mounted Secrets (a directory per secret, a file per
// key) and the custom directory. A required Secret that is not there yet is an
// error: the operator writes the keys after the database is up.
func CollectBundle(ref string, secretDirs map[string]string, customDir string) (Bundle, error) {
	bundle := Bundle{Ref: ref, Secrets: map[string]map[string][]byte{}, Custom: map[string]CustomFile{}}
	for name, dir := range secretDirs {
		values, err := readSecretDir(dir)
		if err != nil {
			return Bundle{}, err
		}
		bundle.Secrets[name] = values
	}
	for _, name := range RequiredSecrets {
		if len(bundle.Secrets[name]) == 0 {
			return Bundle{}, fmt.Errorf("backup: the %s Secret is not there yet", name)
		}
	}
	err := filepath.WalkDir(customDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(customDir, path)
		if relative == FenceFile {
			return nil
		}
		bundle.Custom[relative] = CustomFile{Mode: info.Mode().Perm(), Data: data}
		return nil
	})
	if err != nil {
		return Bundle{}, fmt.Errorf("backup: read %s: %w", customDir, err)
	}
	if _, ok := bundle.Custom["pgsodium_root.key"]; !ok {
		return Bundle{}, errors.New("backup: the Vault root key is not in " + customDir)
	}
	return bundle, nil
}

// readSecretDir reads a mounted Secret. The kubelet keeps the files behind
// ..data symlinks, which are skipped; a missing directory is an empty Secret.
func readSecretDir(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]byte{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: read %s: %w", dir, err)
	}
	values := map[string][]byte{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "..") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("backup: read %s: %w", entry.Name(), err)
		}
		values[entry.Name()] = data
	}
	return values, nil
}

// Encode is the bundle as JSON, with its digest. Maps encode sorted, so the
// same content is the same digest.
func (b Bundle) Encode() ([]byte, string, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

// BundleName is the object name of a bundle taken at a time.
func BundleName(at time.Time, digest string) string {
	return at.UTC().Format(bundleStamp) + "-" + digest[:12] + ".json"
}

// stampTime reads the time back out of a name that starts with a stamp: a
// bundle's or a manifest's.
func stampTime(name string) (time.Time, bool) {
	stamp, _, ok := strings.Cut(name, "-")
	if !ok {
		return time.Time{}, false
	}
	at, err := time.Parse(bundleStamp, stamp)
	return at, err == nil
}

// chooseByTime is the newest stamped object taken at or before the target, or
// the oldest one when all are later: a bundle or a manifest from after the
// target beats none.
func chooseByTime(objects []Object, target Target) (string, bool) {
	type dated struct {
		name string
		at   time.Time
	}
	var bundles []dated
	for _, object := range objects {
		if at, ok := stampTime(object.Name); ok {
			bundles = append(bundles, dated{object.Name, at})
		}
	}
	if len(bundles) == 0 {
		return "", false
	}
	sort.Slice(bundles, func(i, j int) bool { return bundles[i].at.Before(bundles[j].at) })
	if target.Latest {
		return bundles[len(bundles)-1].name, true
	}
	chosen := bundles[0].name
	for _, bundle := range bundles {
		if !bundle.at.After(target.Time) {
			chosen = bundle.name
		}
	}
	return chosen, true
}

// expiredBefore is every stamped object older than cutoff but the newest of
// those, which a restore to the cutoff still needs.
func expiredBefore(objects []Object, cutoff time.Time) []string {
	var old []string
	for _, object := range objects {
		if at, ok := stampTime(object.Name); ok && at.Before(cutoff) {
			old = append(old, object.Name)
		}
	}
	sort.Strings(old)
	if len(old) <= 1 {
		return nil
	}
	return old[:len(old)-1]
}

// DecryptBundle opens a bundle with the armored private key.
func DecryptBundle(privateKey, ciphertext []byte) (Bundle, error) {
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(privateKey))
	if err != nil {
		return Bundle{}, fmt.Errorf("backup: read the private key: %w", err)
	}
	message, err := openpgp.ReadMessage(bytes.NewReader(ciphertext), keys, nil, nil)
	if err != nil {
		return Bundle{}, fmt.Errorf("backup: decrypt the bundle (is this the install's private key?): %w", err)
	}
	data, err := io.ReadAll(message.UnverifiedBody)
	if err != nil {
		return Bundle{}, fmt.Errorf("backup: decrypt the bundle: %w", err)
	}
	var bundle Bundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		return Bundle{}, fmt.Errorf("backup: read the bundle: %w", err)
	}
	return bundle, nil
}

// CheckPrivateKey refuses a key that cannot decrypt: a public key, or a private
// one still locked with a passphrase.
func CheckPrivateKey(armored []byte) error {
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armored))
	if err != nil {
		return fmt.Errorf("not an armored OpenPGP key: %w", err)
	}
	for _, key := range keys.DecryptionKeys() {
		if key.PrivateKey == nil {
			continue
		}
		if key.PrivateKey.Encrypted {
			return errors.New("the private key is locked with a passphrase: export it without one for the restore")
		}
		return nil
	}
	return errors.New("the key holds no private decryption key: a restore needs the private key, not the public one")
}

// WriteCustom writes a bundle's custom directory into dir, owned by uid and gid.
func (b Bundle) WriteCustom(dir string, uid, gid int) error {
	for name, file := range b.Custom {
		clean := filepath.Clean("/" + name)
		if clean == "/"+FenceFile {
			continue
		}
		path := filepath.Join(dir, clean)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, file.Data, file.Mode); err != nil {
			return err
		}
		if err := os.Chmod(path, file.Mode); err != nil {
			return err
		}
		if err := os.Lchown(path, uid, gid); err != nil && !errors.Is(err, os.ErrPermission) {
			return err
		}
	}
	return nil
}
