// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
)

// What a container reads over sfev.sock is masked in its logs; when those
// values cannot be read, the logs are refused instead of shown unmasked.
func TestSocketValuesAreMaskedOrLogsRefused(t *testing.T) {
	m := &Manager{driver: &DockerDriver{}}
	if _, err := m.socketRedactionValues(context.Background(), "workload/task/t/a/w", containerops.MaxRedactionBytes); !errors.Is(err, containerops.ErrRedaction) {
		t.Fatal("no socket provider still gave values", err)
	}
	m.driver.Sockets = &SecretSockets{Root: t.TempDir()}
	if _, err := m.socketRedactionValues(context.Background(), "workload/task/t/a/w", containerops.MaxRedactionBytes); !errors.Is(err, containerops.ErrRedaction) {
		t.Fatal("no value hook still gave values", err)
	}
	fail := true
	var asked string
	if err := m.AttachSecretSocketValues(func(_ context.Context, key string) (map[string][]byte, error) {
		asked = key
		if fail {
			return nil, errors.New("renewal pending")
		}
		return map[string][]byte{"B": []byte("bee-value"), "A": []byte("ay-value")}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if m.AttachSecretSocketValues(func(context.Context, string) (map[string][]byte, error) { return nil, nil }) == nil {
		t.Fatal("second value hook attached")
	}
	if _, err := m.socketRedactionValues(context.Background(), "workload/task/t/a/w", containerops.MaxRedactionBytes); !errors.Is(err, containerops.ErrRedaction) || asked != "workload/task/t/a/w" {
		t.Fatal("unreadable values did not refuse the logs", err, asked)
	}
	fail = false
	values, err := m.socketRedactionValues(context.Background(), "workload/task/t/a/w", containerops.MaxRedactionBytes)
	if err != nil || len(values) != 2 || values[0].Reference != "sfev/A" || string(values[0].Value) != "ay-value" || values[1].Reference != "sfev/B" {
		t.Fatal("socket values not in key order", values, err)
	}
	if _, err := m.socketRedactionValues(context.Background(), "workload/task/t/a/w", len("ay-value")+1); !errors.Is(err, containerops.ErrRedaction) {
		t.Fatal("values over the redaction budget accepted", err)
	}
	stdout, _, _, err := readRedactedObservationLogs(observationTestBody{strings.NewReader("token=bee-value ok"), new(bool)}, true, containerops.MaxOutput, values)
	if err != nil || string(stdout) == "" || strings.Contains(string(stdout), "bee-value") {
		t.Fatal("socket value escaped the logs", string(stdout), err)
	}
}
