# 0028: Backups beyond a project's database

Date: 2026-11-30. Status: decided with Marco.

## Context

An audit of every piece of persistent state on an install (2026-11-30) found what decision 0024 left out: a project's Storage files have no backup at all; a restore always makes a new ref, so the site, functions, domains, app, auth settings and mail stay behind on the old one; the platform database is dumped once a day while projects lose at most a minute; dumps are kept by count, so a new install on the same prefix pushes out the old one's; an install without backup options backs up nothing and does not say so; the install's own settings are not in the bucket; and a whole server has never been rebuilt from the backups.

## Decision

- **Storage files are backed up, encrypted, next to the database archive.** A sidecar on the Storage pod, from the `sibilla-backup` image, uploads every new file under `<prefix>/projects/<ref>/<backend>/storage/`, encrypted with the install's OpenPGP public key, content-addressed so a file is sent once, and writes a manifest of the bucket's tree at least every minute. A deleted or overwritten file stays in the backup for the retention the database has. Storage keeps writing to the server's disk: the files stay on the owner's server, and the copy in S3 is unreadable without the private key.
- **A restore brings the files back with the database,** to the newest manifest not after the database's target time.
- **A restore can go into the same ref.** `admin restore --into <ref>` rebuilds the backend of a project whose row exists, so the site, functions, domains, app, auth settings and mail it already has line up with its data again. A restore into a new project stays as it is.
- **A whole server can be rebuilt from the bucket and the private key,** with a written procedure that the box test runs.
- **The platform database is archived continuously,** with the same WAL-G sidecar as a project's, and its daily dump stays as the portable copy.
- **Backups are kept by age, not by count,** and an install refuses a prefix that holds another install's backups unless told to take it over.
- **An install without backups says so** at the end of every install and upgrade, and in the console's settings.
- **The install's settings go to the bucket** (`install.env`, which holds no secret) with every platform backup.
- **The certificate burst of a rebuild is documented,** with the wildcard certificate as the way around it.

## Why

- The files are as much the owner's data as the rows: a project using Storage today loses them with the disk.
- Writing Storage straight to S3 was considered and rejected: the files would leave the owner's server, sit in clear at the provider unless the bucket encrypts them, and a delete would be final unless the bucket keeps versions. A backup keeps the files local and gives the copy the same encryption and the same restore as the database.
- A restore that changes the ref breaks every client that knows the API URL and strands everything the platform keeps by ref.
- The platform database holds who may sign in and every deploy: losing a day of it is the largest loss window on an install.

## Plan

1. Storage files: the sidecar, the manifests, retention, restore with the database; `docs/spec/projects.md` Backups. (task 076)
2. Restore into the same ref, the rebuild procedure with `install.env` in the bucket and the certificate note, run on the box. (task 078)
3. The platform database archived continuously, retention by age, the prefix check, the warning. (task 079)
