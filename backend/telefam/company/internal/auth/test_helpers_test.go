package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"telefam.company/backend/internal/audit"
	"telefam.company/backend/internal/contacts"
	"telefam.company/backend/internal/fingerprint"
	"telefam.company/backend/internal/mailer"
	"telefam.company/backend/internal/ratelimit"
)

// newTestHandler builds a Handler + mux for end-to-end HTTP tests.
// The returned handler has no Close resources (in-memory only), but tests
// defer h.Close() for forward compatibility.
func newTestHandler(t *testing.T) (*Handler, http.Handler) {
	t.Helper()
	secret := []byte("0123456789abcdef0123456789abcdef")
	fp := fingerprint.NewService(secret)
	limiter := ratelimit.NewLimiter()
	otpSvc := NewOtpService(secret, "https://telefam.company")
	tokens := NewTokenService(secret)
	aud := audit.NewLogger()
	// Unconfigured mailer: OTP request handler tolerates empty config in tests
	// that drive IssueChallenge directly (see createSignedInSession).
	m := mailer.NewResendClient("", "noreply@telefam.company")
	c := contacts.NewService()
	h := NewHandler(fp, limiter, otpSvc, tokens, aud, m, c)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return h, mux
}

// Close is a no-op for the in-memory test handler; it lets tests that were
// written against an httptest.Server-backed helper defer cleanup uniformly.
func (h *Handler) Close() {}

// createSignedInSession creates a signed-in session for email+deviceFP by
// issuing tokens directly (the same TokenService the OTP verify handler uses)
// and registering the canonical user mapping. It returns (accessToken, userID).
// Tokens are issued with the caller's exact deviceFP so subsequent requests
// using that fingerprint pass the token/device binding checks.
func createSignedInSession(t *testing.T, h *Handler, mux http.Handler, email, deviceFP string) (string, string) {
	t.Helper()
	userID := "usr_" + h.fp.HashAccount(email)[:12]
	pair, _, err := h.tokens.IssueInitialPair(userID, email, deviceFP)
	if err != nil {
		t.Fatalf("IssueInitialPair failed: %v", err)
	}
	h.mu.Lock()
	h.emailToUserID[email] = userID
	h.userEmails[userID] = email
	if _, ok := h.profiles[userID]; !ok {
		h.profiles[userID] = storedProfile{UserID: userID, FullName: email, Username: userID}
	}
	// recordTrustedDeviceAndEmailLocked expects the hashed device fingerprint
	// (same value ExtractDeviceFingerprint returns for the raw header value).
	dummyReq := httptest.NewRequest(http.MethodGet, "/", nil)
	dummyReq.Header.Set("X-Telefam-Device-FP", deviceFP)
	hashedFP, fpErr := h.fp.ExtractDeviceFingerprint(dummyReq)
	if fpErr == nil {
		h.recordTrustedDeviceAndEmailLocked(userID, email, hashedFP, dummyReq)
	}
	h.mu.Unlock()
	return pair.AccessToken, userID
}
