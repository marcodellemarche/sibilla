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

// DumpFolder holds the platform database's dumps under the platform path.
const DumpFolder = "dumps/"

// UploadPlatformDump encrypts and uploads a pg_dump custom-format file, then
// deletes the dumps older than the retention, never the newest. It answers the
// object's name.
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
	for _, old := range dumpsToDelete(objects, now) {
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

// dumpsToDelete is every dump taken before the retention's cutoff but the
// newest one, by the time in its name. A name that holds no time is not a dump
// of ours and stays.
func dumpsToDelete(objects []Object, now time.Time) []string {
	cutoff := RetentionCutoff(now)
	var names []string
	for _, object := range objects {
		if _, ok := dumpTime(object.Name); ok {
			names = append(names, object.Name)
		}
	}
	sort.Strings(names)
	var expired []string
	for i, name := range names {
		taken, _ := dumpTime(name)
		if i < len(names)-1 && taken.Before(cutoff) {
			expired = append(expired, name)
		}
	}
	return expired
}

// dumpTime reads the time out of a dump's name, platform-<stamp>.dump.
func dumpTime(name string) (time.Time, bool) {
	stamp, ok := strings.CutPrefix(name, "platform-")
	if !ok {
		return time.Time{}, false
	}
	stamp, ok = strings.CutSuffix(stamp, ".dump")
	if !ok {
		return time.Time{}, false
	}
	taken, err := time.Parse(bundleStamp, stamp)
	return taken, err == nil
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
