package backup

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

// InstallIDObject names the install that writes under a prefix, in clear next
// to its dumps and its record.
const InstallIDObject = DumpFolder + "install-id"

// Claim is what an install found under its prefix and did about it.
type Claim struct {
	// Recorded is the install id that was there, empty for none.
	Recorded string
	// Write says the install's own id goes in.
	Write bool
	// Refusal says why the install must not write under the prefix.
	Refusal string
}

// DecideClaim is the prefix check. Without an id the dumps there are another
// install's for a new install, and its own older ones for an upgraded one.
func DecideClaim(id, recorded string, dumps, fresh, takeOver bool) Claim {
	claim := Claim{Recorded: recorded}
	switch {
	case recorded == id:
	case takeOver:
		claim.Write = true
	case recorded != "":
		claim.Refusal = fmt.Sprintf("the backup prefix holds the backups of another install (%s): pass --backup-take-over to make it this one's, or choose another --backup-prefix", recorded)
	case dumps && fresh:
		claim.Refusal = "the backup prefix holds the backups of another install: pass --backup-take-over to make it this one's, or choose another --backup-prefix"
	default:
		claim.Write = true
	}
	return claim
}

// ClaimPrefix reads the install id under the platform path the WALG points at,
// decides, and writes id when the claim says so.
func ClaimPrefix(ctx context.Context, walg WALG, id string, fresh, takeOver bool) (Claim, error) {
	if strings.TrimSpace(id) == "" {
		return Claim{}, fmt.Errorf("an install id is needed")
	}
	objects, err := walg.ListObjects(ctx, DumpFolder)
	if err != nil {
		return Claim{}, err
	}
	recorded, dumps := "", false
	for _, object := range objects {
		if _, ok := dumpTime(object.Name); ok {
			dumps = true
		}
		if DumpFolder+object.Name != InstallIDObject {
			continue
		}
		stored, err := walg.Run(ctx, 2*time.Minute, nil, nil, "st", "cat", InstallIDObject)
		if err != nil {
			return Claim{}, err
		}
		recorded = strings.TrimSpace(string(stored.Stdout))
	}
	claim := DecideClaim(id, recorded, dumps, fresh, takeOver)
	if !claim.Write {
		return claim, nil
	}
	_, err = walg.Run(ctx, 2*time.Minute, bytes.NewReader([]byte(id+"\n")), nil,
		"st", "put", "--no-compress", "--no-encrypt", "--read-stdin", InstallIDObject)
	return claim, err
}
