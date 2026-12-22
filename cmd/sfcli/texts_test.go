// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func rowText(r cli.Rows) string {
	var b strings.Builder
	for _, row := range r.Rows {
		b.WriteString(strings.Join(row, " | "))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestTheMissingVolumeLimitTextNamesAllAndWhoRunsIt(t *testing.T) {
	text := resultCodes[state.VolumeLimitMissing]
	for _, want := range []string{"--all", "system administrator", "without --size"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q is missing from: %s", want, text)
		}
	}
}

func TestHelpHidesNoInputAndNamesTheEnvironmentVariables(t *testing.T) {
	var out, diag bytes.Buffer
	run([]string{"--help"}, &out, &diag)
	help := out.String() + diag.String()
	if strings.Contains(help, "no-input") || strings.Contains(help, "wallet-password-fd") {
		t.Fatalf("a refused option is listed:\n%s", help)
	}
	for _, want := range []string{"SFC_NONINTERACTIVE=1", "SFC_WALLET_PASSWORD_FILE"} {
		if !strings.Contains(help, want) {
			t.Fatalf("%s is not named in help:\n%s", want, help)
		}
	}
}

func TestTheWalletPasswordRefusalNamesTheFileVariableNotTheDescriptor(t *testing.T) {
	t.Setenv("SFC_WALLET_PASSWORD_FILE", "")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	_, err := readWalletPassword(walletFD{}, false, "wallet", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "SFC_WALLET_PASSWORD_FILE") || strings.Contains(err.Error(), "wallet-password-fd") {
		t.Fatalf("refusal = %v", err)
	}
}

func TestStorageSpaceIsATableWithNamesAndTextUUIDs(t *testing.T) {
	var uuid [16]byte
	for i := range uuid {
		uuid[i] = byte(i + 1)
	}
	got := rowText(capacityRows([]nodestorage.Capacity{{Node: "jay1", Filesystem: "/dev/sda1", UUID: uuid, Roots: 2, Total: 10 << 30, Free: 4 << 30, Available: 3 << 30}}))
	for _, want := range []string{"jay1", "/dev/sda1", "01020304-0506-0708-090a-0b0c0d0e0f10", "10"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q is missing from:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[1 2 3") {
		t.Fatalf("a byte array is printed as numbers:\n%s", got)
	}
}

func TestAVolumeShowsItsKeysAsHexAndItsNodeAsAName(t *testing.T) {
	var v control.VolumeView
	v.Owner = volumes.Owner{Node: "jay2", Native: "sfc-v-1"}
	v.Owner.Key[0], v.NativeBinding[1] = 0xab, 0xcd
	got := rowText(volumeRows(v))
	for _, want := range []string{"jay2", "sfc-v-1", "ab00", "00cd"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q is missing from:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[171") {
		t.Fatalf("a byte array is printed as numbers:\n%s", got)
	}
}

func TestAnAnchorAMergeKeyAndADollarAreRefusedWithLineAndFix(t *testing.T) {
	for _, c := range []struct{ name, doc, code, line, fix string }{
		{"dollar", "name: a\nx: $HOME\n", "INTERPOLATION_OR_NUL_FORBIDDEN", "line 2", "x-sfc.lifecycle.scripts"},
		{"alias", "name: a\nb: &x 1\nc: *x\n", "TREE_BUDGET_OR_ALIAS", "line 3", "write the value out"},
		{"merge", "name: a\nb: {<<: {c: 1}}\n", "DUPLICATE_OR_NONSTRING_KEY", "line 2", "merge key"},
		{"duplicate", "name: a\nname: b\n", "DUPLICATE_OR_NONSTRING_KEY", "line 2", "keep one"},
		{"nonstring", "name: a\n1: b\n", "DUPLICATE_OR_NONSTRING_KEY", "line 2", "quotes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := deployment.ParseApp([]byte(c.doc))
			var in *deployment.InputError
			if !errors.As(err, &in) || in.Code != c.code {
				t.Fatalf("err = %v, want code %s", err, c.code)
			}
			if err.Error() != c.code+": document" {
				t.Fatalf("the error text changed (a reducer may commit it): %q", err.Error())
			}
			var shown bytes.Buffer
			failure(&shown, err, 1)
			if !strings.Contains(shown.String(), c.line) || !strings.Contains(shown.String(), c.fix) {
				t.Fatalf("%q lacks %q and %q", shown.String(), c.line, c.fix)
			}
			if strings.Contains(shown.String(), "HOME") {
				t.Fatalf("the value is in the message: %q", shown.String())
			}
		})
	}
}

func TestTheHelpTextsSayWhatTheyMust(t *testing.T) {
	var g globals
	for _, c := range []struct {
		name string
		cmd  *cli.Command
		want string
	}{
		{"app check", appCheckCommand(&g), "app diff"},
		{"registry create", registryCreateCommand(&g), "volume register"},
		{"ingress tree", ingressTreeCommand(&g), "every tenant's hosts"},
	} {
		if !strings.Contains(c.cmd.Long+c.cmd.Short, c.want) {
			t.Fatalf("%s help lacks %q", c.name, c.want)
		}
	}
}
