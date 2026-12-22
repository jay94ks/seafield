// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterbackup"
)

// certificateExportCommand takes one certificate with its private key out
// of a cluster backup file. The cluster seals every key under its master
// key, which only voters and backups hold, and a backup carries the sealed
// bodies its voter held, so the export works offline from a backup
// (`sfcli cluster backup create`) and needs no server.
func certificateExportCommand(g *globals) *cli.Command {
	var keys backupKeyFlags
	var backup, out string
	return &cli.Command{
		Name:  "export",
		Args:  "ID",
		Short: "Take a certificate and its private key out of a cluster backup file",
		Long: `Reads a cluster backup file (sfcli cluster backup create) with its backup
key, finds the certificate whose record ID (16 hex digits, as ` + "`certificate list`" + ` shows)
or leaf fingerprint starts with ID, and writes its chain and private key as
PEM files into --out, which must not hold them yet: <id>.chain.pem and
<id>.key.pem, both mode 0600. It needs no server.

A backup holds the certificates its voter held when it was made; the ones
that voter held no body for are not in it (the backup's summary says how many).

The backup file is the encrypted copy to keep. The exported key file is
plain PEM: put it back with
  sfcli certificate import --chain <id>.chain.pem --key <id>.key.pem
and delete it, or keep it only where the backup key is kept.`,
		Flags: func(fs *flag.FlagSet) {
			keys.register(fs)
			fs.StringVar(&backup, "backup", "", "cluster backup `file`")
			fs.StringVar(&out, "out", "", "`directory` to write the PEM files into")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 1 || backup == "" || out == "" {
				return cli.Usagef("export takes the certificate ID, --backup and --out")
			}
			prefix := strings.ToLower(args[0])
			if len(prefix) < 8 || strings.Trim(prefix, "0123456789abcdef") != "" {
				return cli.Usagef("give at least 8 hex digits of the certificate ID")
			}
			key, err := keys.key(g, c, false)
			if err != nil {
				return err
			}
			defer key.Clear()
			f, err := os.Open(backup)
			if err != nil {
				return err
			}
			defer f.Close()
			contents, body, err := clusterbackup.Open(f, key)
			if err != nil {
				return errors.New("the backup does not open: wrong backup key, or the file is damaged")
			}
			defer clear(contents.Master)
			m := contents.Manifest
			if clusterbackup.VerifySignature(m, contents.Signature) != nil || clusterbackup.MasterCheck(m.Cluster, contents.Master) != m.MasterCheck {
				return errors.New("the backup does not verify: wrong backup key, or the file is damaged")
			}
			snapshot, section, err := clusterbackup.Sections(m, body)
			if err != nil {
				return errors.New("the backup does not verify: wrong backup key, or the file is damaged")
			}
			_, st, err := cluster.ReadSnapshot(m.Cluster, bytes.NewReader(snapshot))
			if err != nil {
				return fmt.Errorf("the backup's state does not read: %w", err)
			}
			bodies, backupKeys, err := certstore.DecodeBackup(m.Cluster, section)
			if err != nil {
				return err
			}
			book, err := control.Policy{Cluster: m.Cluster, BootstrapKey: m.Admin, TrustRoot: m.TrustRoot, Genesis: m.Genesis}.CertRecords(st)
			if err != nil {
				return err
			}
			// A record is chosen by its own id, or by the fingerprint of the
			// certificate held for it (or the fingerprint it had in 0.1).
			var found []certstore.CertBody
			for _, b := range bodies {
				rec, ok := book.Record(b.ID)
				if !ok {
					continue
				}
				if strings.HasPrefix(b.ID.String(), prefix) || strings.HasPrefix(b.Certificate.Metadata.ID.String(), prefix) || rec.Adopted != nil && strings.HasPrefix(rec.Adopted.OldID.String(), prefix) {
					found = append(found, b)
				}
			}
			switch len(found) {
			case 0:
				if m.CertificatesMissing > 0 {
					return fmt.Errorf("the backup has no certificate %s (its voter held no body for %d of the records)", prefix, m.CertificatesMissing)
				}
				return fmt.Errorf("the backup has no certificate %s", prefix)
			case 1:
			default:
				return fmt.Errorf("%s matches %d certificates; give more digits", prefix, len(found))
			}
			v := found[0].Certificate
			// The certificate's data key is in the backup, sealed under the
			// backup's master key; the body opens with it.
			var data []byte
			for _, k := range backupKeys {
				if k.ID == v.Metadata.ID {
					if data, err = certstore.OpenBackupKey(contents.Master, k.ID, k.Sealed); err != nil {
						data = nil
					}
					break
				}
			}
			if data == nil {
				return errors.New("the certificate's key does not open with the backup's master key")
			}
			defer clear(data)
			material, err := certstore.OpenMaterial(v, data)
			if err != nil {
				return errors.New("the certificate's key does not open with the backup's master key")
			}
			defer material.Clear()
			id := found[0].ID.String()
			chainPath, keyPath := filepath.Join(out, id+".chain.pem"), filepath.Join(out, id+".key.pem")
			for _, p := range []string{chainPath, keyPath} {
				if _, err := os.Lstat(p); err == nil {
					return fmt.Errorf("%s already exists", p)
				}
			}
			if err := writeNewPrivateFile(chainPath, material.Chain); err != nil {
				return err
			}
			if err := writeNewPrivateFile(keyPath, material.Key); err != nil {
				_ = os.Remove(chainPath)
				return err
			}
			fmt.Fprintf(c.Out, "Exported %s (%s, until %s) from backup %s:\n  %s\n  %s\n", id, strings.Join(v.Metadata.Hosts, ", "), time.Unix(v.Metadata.NotAfter, 0).UTC().Format(time.RFC3339), m.Operation, chainPath, keyPath)
			fmt.Fprintln(c.Err, "The key file is not encrypted. Keep it only where the backup key is kept, or delete it after use.")
			return nil
		},
	}
}

// writeNewPrivateFile creates path with mode 0600, never over an existing file.
func writeNewPrivateFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}
