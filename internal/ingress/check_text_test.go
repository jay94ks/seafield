// SPDX-License-Identifier: Apache-2.0

package ingress

import "testing"

func TestCheckFailureTextNamesServiceRequestAndAnswer(t *testing.T) {
	b := BackendSpec{ID: "shell"}
	s := Spec{Services: []Service{{Backends: []BackendSpec{b}, Source: &ServiceSource{Service: "garage-s2", Port: 3900}}}}
	text := checkFailureText(checkAsk(s, b), "http-403", "shell 10.1.0.2:3900")
	if text != "garage-s2:3900: GET / answered 403 (backend shell 10.1.0.2:3900)" {
		t.Fatal(text)
	}
	if service, port, ok := CheckTarget(text); !ok || service != "garage-s2" || port != 3900 {
		t.Fatal(service, port, ok)
	}
	text = checkFailureText(checkAsk(Spec{}, b), "upstream-dial-timeout", "shell 10.1.0.2:3900")
	if text != "GET / failed: upstream-dial-timeout (backend shell 10.1.0.2:3900)" {
		t.Fatal(text)
	}
	if _, _, ok := CheckTarget(text); ok {
		t.Fatal("a text without a service named one")
	}
}
