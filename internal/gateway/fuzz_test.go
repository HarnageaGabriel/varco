package gateway

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

// FuzzParse checks that no manifest can panic the parser and that parsing is
// deterministic for any input.
//
// Seeds cover the document shapes varco promises to accept: a v1 HTTPRoute, a
// v1 Gateway, a List, a multi-document stream, a rejected v1beta1 HTTPRoute, a
// skipped unsupported kind, a silently skipped Ingress (Gateway API v1
// specification, https://gateway-api.sigs.k8s.io/reference/spec/) and malformed
// YAML.
func FuzzParse(f *testing.F) {
	seeds := []string{
		"apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: a\nspec:\n  hostnames:\n    - a.example.com\n  rules:\n    - matches:\n        - path:\n            type: PathPrefix\n            value: /a\n      backendRefs:\n        - name: a\n          port: 80\n",
		"apiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata:\n  name: edge\nspec:\n  gatewayClassName: envoy\n  listeners:\n    - name: http\n      port: 80\n      protocol: HTTP\n",
		"apiVersion: v1\nkind: List\nitems:\n  - apiVersion: gateway.networking.k8s.io/v1\n    kind: HTTPRoute\n    metadata:\n      name: b\n",
		"---\napiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata:\n  name: edge\n---\n",
		"apiVersion: gateway.networking.k8s.io/v1beta1\nkind: HTTPRoute\nmetadata:\n  name: beta\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n",
		"apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: owned\n",
		"apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: [unterminated\n",
		"null",
		"- a\n- b\n",
		"{",
		"",
		strings.Repeat("[", 10000) + "0" + strings.Repeat("]", 10000),
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		first, firstSkipped, err := Parse(bytes.NewReader(data))
		if err != nil {
			return
		}
		for _, skipped := range firstSkipped {
			if len(skipped.Kind) > maxSkippedKindLength {
				t.Fatalf("skipped kind length = %d, want at most %d", len(skipped.Kind), maxSkippedKindLength)
			}
			if len(skipped.Namespace) > maxSkippedNameLength || len(skipped.Name) > maxSkippedNameLength {
				t.Fatalf("skipped identity exceeds the %d-byte bound: %#v", maxSkippedNameLength, skipped)
			}
			for _, value := range []string{skipped.Kind, skipped.Namespace, skipped.Name} {
				if strings.ContainsFunc(value, unicode.IsControl) {
					t.Fatalf("skipped identity %q contains control characters", value)
				}
			}
		}
		second, secondSkipped, err := Parse(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("second parse of the same input failed: %v", err)
		}
		if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(firstSkipped, secondSkipped) {
			t.Fatalf("parse is not deterministic: %#v/%#v vs %#v/%#v", first, firstSkipped, second, secondSkipped)
		}
	})
}
