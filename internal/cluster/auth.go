package cluster

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net"
	"strings"
)

// IsLoopbackHost reports whether host refers exclusively to a loopback address
// (localhost, 127.0.0.0/8, ::1, [::1], or ::ffff:127.0.0.1).
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// ValidateCoordinatorBind fails closed when binding a Coordinator to a non-loopback
// host (including empty host) without configuring a non-empty cluster bearer token.
func ValidateCoordinatorBind(host, token string) error {
	if !IsLoopbackHost(host) && strings.TrimSpace(token) == "" {
		return errors.New("refusing to bind coordinator on non-loopback host without a cluster token")
	}
	return nil
}

// ConstantTimeBearerMatch validates an HTTP Authorization header carrying a Bearer token
// using SHA-256 digests and crypto/subtle.ConstantTimeCompare so neither token contents
// nor token length leak through timing side channels.
func ConstantTimeBearerMatch(authHeader, expectedToken string) bool {
	if strings.TrimSpace(expectedToken) == "" {
		return false
	}
	scheme, presented, found := strings.Cut(authHeader, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	if presented == "" || strings.ContainsAny(presented, " \t\r\n") {
		return false
	}
	expectedHash := sha256.Sum256([]byte(expectedToken))
	presentedHash := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(presentedHash[:], expectedHash[:]) == 1
}
