package backup

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// Fingerprint is the fingerprint of an armored OpenPGP key's primary key, in
// upper-case hex as gpg prints it. The public and the private half of a pair
// have the same one.
func Fingerprint(armored []byte) (string, error) {
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armored))
	if err != nil {
		return "", fmt.Errorf("not an armored OpenPGP key: %w", err)
	}
	if len(keys) == 0 || keys[0].PrimaryKey == nil {
		return "", errors.New("the armored block holds no key")
	}
	return strings.ToUpper(hex.EncodeToString(keys[0].PrimaryKey.Fingerprint)), nil
}

// FileFingerprint is the fingerprint of the key in a file.
func FileFingerprint(path string) (string, error) {
	armored, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return Fingerprint(armored)
}

// ShortKey is the last sixteen digits of a fingerprint, which is gpg's long key
// ID: enough to tell two keys apart at a glance.
func ShortKey(fingerprint string) string {
	if len(fingerprint) <= 16 {
		return fingerprint
	}
	return fingerprint[len(fingerprint)-16:]
}

// backupUserData is what the sidecar writes into a base backup's sentinel: the
// key it was encrypted with, which WAL-G itself does not record.
type backupUserData struct {
	Key string `json:"key"`
}

// UserData is the --add-user-data of a base backup encrypted with key.
func UserData(key string) string {
	data, _ := json.Marshal(backupUserData{Key: key})
	return string(data)
}

// Key is the fingerprint of the key the base backup is encrypted with, or ""
// for one made before the sidecar recorded it.
func (b BaseBackup) Key() string {
	var data backupUserData
	if len(b.UserData) == 0 || json.Unmarshal(b.UserData, &data) != nil {
		return ""
	}
	return data.Key
}
