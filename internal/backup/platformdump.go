package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// DumpsKept is how many dumps of the platform database stay in the bucket.
const DumpsKept = 7

// DumpFolder holds the platform database's dumps under the platform path.
const DumpFolder = "dumps/"

// UploadPlatformDump encrypts and uploads a pg_dump custom-format file, then
// keeps only the newest DumpsKept. It prints the object's name.
func UploadPlatformDump(ctx context.Context, walg WALG, file string, now time.Time) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(data, []byte("PGDMP")) {
		return "", fmt.Errorf("%s is not a pg_dump custom-format file", file)
	}
	// pg_dump -Fc compresses already, so WAL-G only encrypts.
	name := DumpFolder + "platform-" + now.UTC().Format(bundleStamp) + ".dump"
	if _, err := walg.Run(ctx, 30*time.Minute, bytes.NewReader(data), nil, "st", "put", "--no-compress", "--read-stdin", name); err != nil {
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
