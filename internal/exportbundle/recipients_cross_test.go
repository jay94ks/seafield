// SPDX-License-Identifier: Apache-2.0

package exportbundle_test

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// The recipients document the new cluster writes (control.ImportRecipients)
// is read by the exporter's parser: same voters, same fingerprint, so the
// fingerprint an operator reads off the new cluster is the one the exporter
// checks. A change to either side's fingerprint or report bytes breaks this.
func TestRecipientsOfTheClusterParseInTheExporter(t *testing.T) {
	cluster := [32]byte{7}
	doc := control.ImportRecipients{Schema: 1, Cluster: cluster, Epoch: 3}
	for i := byte(1); i <= 3; i++ {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		var key, seal [32]byte
		copy(key[:], pub)
		seal[0], seal[1] = 0xA0, i
		rep := control.NodeSealReport{Schema: 1, Cluster: cluster, Reporter: key, Epoch: 1, At: 5, Seal: seal}
		rep.Signature = ed25519.Sign(priv, control.NodeSealBytes(rep))
		doc.Voters = append(doc.Voters, control.ImportRecipient{Key: key, Seal: seal, Report: rep})
	}
	if err := doc.Verify(); err != nil {
		t.Fatal(err)
	}
	raw, err := control.MarshalRecipients(doc)
	if err != nil {
		t.Fatal(err)
	}
	rec, fp, err := exportbundle.ParseRecipients(raw, doc.Fingerprint())
	if err != nil || fp != doc.Fingerprint() || rec.Cluster != cluster || rec.Epoch != 3 || len(rec.Voters) != 3 {
		t.Fatalf("%+v %q %v", rec, fp, err)
	}
	if _, _, err := exportbundle.ParseRecipients(raw, "0000"); err == nil {
		t.Fatal("a wrong fingerprint was accepted")
	}
	if _, _, err := exportbundle.ParseRecipients(raw, ""); err == nil {
		t.Fatal("a missing fingerprint was accepted")
	}
	bad := doc
	bad.Voters = append([]control.ImportRecipient(nil), doc.Voters...)
	bad.Voters[0].Seal[5] ^= 1
	rawBad, _ := control.MarshalRecipients(bad)
	if _, _, err := exportbundle.ParseRecipients(rawBad, bad.Fingerprint()); err == nil {
		t.Fatal("a seal key the voter did not sign was accepted")
	}
}
