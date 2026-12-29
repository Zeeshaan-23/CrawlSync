package cluster

import (
	"strings"
	"testing"
)

func TestProtocolValidateWorkerID(t *testing.T) {
	valid := []string{
		"worker-1",
		"node_01.local",
		"A",
		strings.Repeat("a", 128),
	}
	for _, id := range valid {
		if err := ValidateWorkerID(id); err != nil {
			t.Errorf("ValidateWorkerID(%q) returned unexpected error: %v", id, err)
		}
	}

	invalid := []string{
		"",
		strings.Repeat("a", 129),
		"worker 1",
		"worker/1",
		"../w1",
		"worker\n1",
		"<script>alert(1)</script>",
		"worker:1",
	}
	for _, id := range invalid {
		if err := ValidateWorkerID(id); err == nil {
			t.Errorf("ValidateWorkerID(%q) expected error, got nil", id)
		}
	}
}

func TestAuthIsLoopbackHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"localhost", true},
		{"LOCALHOST", true},
		{"::1", true},
		{"[::1]", true},
		{"::ffff:127.0.0.1", true},
		{"", false},
		{"0.0.0.0", false},
		{"::", false},
		{"192.168.1.10", false},
		{"example.com", false},
		{"127.0.0.1:8080", false},
	}

	for _, tc := range tests {
		if got := IsLoopbackHost(tc.host); got != tc.want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestAuthValidateCoordinatorBind(t *testing.T) {
	const secret = "super-secret-cluster-token"

	if err := ValidateCoordinatorBind("127.0.0.1", ""); err != nil {
		t.Errorf("loopback with empty token should succeed, got: %v", err)
	}
	if err := ValidateCoordinatorBind("localhost", ""); err != nil {
		t.Errorf("localhost with empty token should succeed, got: %v", err)
	}
	if err := ValidateCoordinatorBind("::1", ""); err != nil {
		t.Errorf("IPv6 loopback with empty token should succeed, got: %v", err)
	}
	if err := ValidateCoordinatorBind("0.0.0.0", secret); err != nil {
		t.Errorf("non-loopback with token should succeed, got: %v", err)
	}

	for _, host := range []string{"", "0.0.0.0", "::", "192.168.1.10", "example.com"} {
		err := ValidateCoordinatorBind(host, "")
		if err == nil {
			t.Errorf("ValidateCoordinatorBind(%q, \"\") expected error, got nil", host)
		}
		err = ValidateCoordinatorBind(host, "   ")
		if err == nil {
			t.Errorf("ValidateCoordinatorBind(%q, whitespace) expected error, got nil", host)
		}
	}
}

func TestAuthConstantTimeBearerMatch(t *testing.T) {
	const token = "s3cr3t-clust3r-t0k3n"

	tests := []struct {
		name     string
		header   string
		expected string
		want     bool
	}{
		{"exact match", "Bearer " + token, token, true},
		{"lowercase scheme", "bearer " + token, token, true},
		{"mixed case scheme", "BeArEr " + token, token, true},
		{"missing header", "", token, false},
		{"wrong scheme", "Basic " + token, token, false},
		{"empty expected token", "Bearer " + token, "", false},
		{"whitespace expected token", "Bearer    ", "   ", false},
		{"prefix mismatch", "Bearer " + token[:6], token, false},
		{"suffix extra char", "Bearer " + token + "x", token, false},
		{"leading extra space", "Bearer  " + token, token, false},
		{"trailing extra space", "Bearer " + token + " ", token, false},
		{"leading space before scheme", " Bearer " + token, token, false},
		{"no space separator", "Bearer" + token, token, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ConstantTimeBearerMatch(tc.header, tc.expected); got != tc.want {
				t.Errorf("ConstantTimeBearerMatch(%q, ...) = %v, want %v", tc.header, got, tc.want)
			}
		})
	}
}
