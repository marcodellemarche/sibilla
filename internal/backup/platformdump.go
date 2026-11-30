package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// DumpsKept is how many dumps of the platform database stay in the bucket.
const DumpsKept = 7

// DumpFolder holds the platform database's dumps under the platform path.
const DumpFolder = "dumps/"

// UploadPlatformDump encrypts and uploads a pg_dump custom-format file, then
// keeps only the newest DumpsKept. It prints the object's name.
func UploadPlatformDump(ctx context.Context, walg WALG, publicKey, file string, now time.Time) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(data, []byte("PGDMP")) {
		return "", fmt.Errorf("%s is not a pg_dump custom-format file", file)
	}
	encrypted, err := encryptBinary(publicKey, data)
	if err != nil {
		return "", err
	}
	// pg_dump -Fc compresses already, and the encryption is ours: WAL-G marks
	// its messages as text, which gpg --decrypt then rewrites.
	name := DumpFolder + "platform-" + now.UTC().Format(bundleStamp) + ".dump"
	if _, err := walg.Run(ctx, 30*time.Minute, bytes.NewReader(encrypted), nil, "st", "put", "--no-compress", "--no-encrypt", "--read-stdin", name); err != nil {
		return "", err
	}
	objects, err := walg.ListObjects(ctx, DumpFolder)
	if err != nil {
		return name, err
	}
	for _, old := range dumpsToDelete(objects) {
		if _, err := walg.Run(ctx, 5*time.Minute, nil, nil, "st", "rm", DumpFolder+old); err != nil {
			return name, err
		}
	}
	return name, nil
}

// InstallRecord is install.sh's record of the install, next to the dumps and in
// clear: it holds no secret, and a rebuild reads it before it has a server.
const InstallRecord = DumpFolder + "install.env"

// UploadInstallRecord writes the install's record next to the dumps, replacing
// the one there. It prints the object's name.
func UploadInstallRecord(ctx context.Context, walg WALG, file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if _, err := walg.Run(ctx, 5*time.Minute, bytes.NewReader(data), nil, "st", "put", "--no-compress", "--no-encrypt", "--read-stdin", InstallRecord); err != nil {
		return "", err
	}
	return InstallRecord, nil
}

// dumpsToDelete is every dump but the newest DumpsKept; the names sort by time.
func dumpsToDelete(objects []Object) []string {
	var names []string
	for _, object := range objects {
		if strings.HasPrefix(object.Name, "platform-") {
			names = append(names, object.Name)
		}
	}
	sort.Strings(names)
	if len(names) <= DumpsKept {
		return nil
	}
	return names[:len(names)-DumpsKept]
}

// encryptBinary encrypts data to the armored public key in a binary literal
// packet, so any OpenPGP tool gives back the same bytes.
func encryptBinary(publicKey string, data []byte) ([]byte, error) {
	armored, err := os.ReadFile(publicKey)
	if err != nil {
		return nil, err
	}
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armored))
	if err != nil {
		return nil, fmt.Errorf("read the public key: %w", err)
	}
	var out bytes.Buffer
	writer, err := openpgp.Encrypt(&out, keys, nil, &openpgp.FileHints{IsBinary: true}, nil)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
