package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	sanitizer "telefam.company/backend/internal/errors"
	"telefam.company/backend/internal/security"
	"telefam.company/backend/internal/verification"
)

// ensureVerificationService lazily builds the verification service wired to
// the host handler's profiles, audit log, notifications, and payment gateways.
func (h *Handler) ensureVerificationService() *verification.Service {
	gateways := h.ensureStarsService().Gateways
	h.mu.Lock()
	if h.verification == nil {
		h.verification = verification.NewService(verification.HostHooks{
			ResolveUser: func(userID string) (string, string, string) {
				h.mu.Lock()
				defer h.mu.Unlock()
				prof, hasProf := h.profiles[userID]
				email := h.userEmails[userID]
				if hasProf {
					return prof.FullName, prof.Username, email
				}
				if du, _, ok := h.contacts.GetUserForViewer("", userID); ok {
					return du.FullName, du.Username, email
				}
				return "", "", email
			},
			ResolveEmail: func(userID string) string {
				h.mu.Lock()
				defer h.mu.Unlock()
				return h.userEmails[userID]
			},
			AIReviewer: verification.NewEnvAIReviewer(),
			AuditRecord: func(userID, event, deviceFP, ipFP string, meta map[string]string) {
				h.audit.Record(userID, event, deviceFP, ipFP, meta)
			},
			NotifyUser: func(userID, title, body, refID string) {
				h.emitUserNotification(userID, userID, "verification", title, body, refID, "", "")
			},
			PublicBase: strings.TrimSpace(os.Getenv("TELEFAM_PUBLIC_BASE_URL")),
			Gateways:   gateways,
		})
	}
	svc := h.verification
	h.mu.Unlock()
	return svc
}

func writeVerificationErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, verification.ErrNotFound):
		sanitizer.WriteSanitizedError(w, http.StatusNotFound, "verification_not_found", err, "Verification resource not found.")
	case errors.Is(err, verification.ErrForbidden):
		sanitizer.WriteSanitizedError(w, http.StatusForbidden, "verification_forbidden", err, "Access denied.")
	case errors.Is(err, verification.ErrTierConflict):
		sanitizer.WriteSanitizedError(w, http.StatusConflict, "verification_tier_conflict", err, "Tier pricing changed. Please review the updated total.")
	case errors.Is(err, verification.ErrInvalidStatus):
		sanitizer.WriteSanitizedError(w, http.StatusConflict, "verification_invalid_status", err, "Application status does not allow this action.")
	case errors.Is(err, verification.ErrPaymentRequired):
		sanitizer.WriteSanitizedError(w, http.StatusPaymentRequired, "verification_payment_required", err, "Payment is required before submitting documents.")
	case errors.Is(err, verification.ErrAmountMismatch):
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "verification_amount_mismatch", err, "Payment amount mismatch.")
	case errors.Is(err, verification.ErrInvalidSignature):
		sanitizer.WriteSanitizedError(w, http.StatusUnauthorized, "verification_bad_webhook_sig", err, "Invalid signature.")
	case errors.Is(err, verification.ErrGatewayUnavailable):
		sanitizer.WriteSanitizedError(w, http.StatusBadGateway, "verification_gateway_unavailable", err, "Payment provider is temporarily unavailable.")
	case errors.Is(err, verification.ErrUnsupportedProvider), errors.Is(err, verification.ErrInvalidInput):
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "verification_invalid_input", err, err.Error())
	default:
		sanitizer.WriteSanitizedError(w, http.StatusInternalServerError, "verification_internal_error", err, sanitizer.GenericErrorMessage)
	}
}

// ---------- Overview & badges ----------

func (h *Handler) handleGetVerificationOverview(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	country := security.SanitizeText(r.URL.Query().Get("country_iso"), 4, false)
	if country == "" {
		country = security.SanitizeText(r.URL.Query().Get("country"), 4, false)
	}
	overview := h.ensureVerificationService().GetOverview(claims.UserID, country)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, overview)
}

func (h *Handler) handleGetVerificationBadges(w http.ResponseWriter, r *http.Request) {
	_, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("user_ids"))
	var ids []string
	if raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if id := strings.TrimSpace(part); id != "" && len(ids) < 100 {
				ids = append(ids, id)
			}
		}
	}
	resp := h.ensureVerificationService().GetBadges(ids)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

// ---------- Applications ----------

type startVerificationRequest struct {
	TierCode     string `json:"tier_code"`
	BillingCycle string `json:"billing_cycle"`
	CountryISO   string `json:"country_iso"`
}

func (h *Handler) handleStartVerificationApplication(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	var req startVerificationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_start", err, sanitizer.GenericErrorMessage)
		return
	}
	country := security.SanitizeText(req.CountryISO, 4, false)
	app, err := h.ensureVerificationService().StartApplication(claims.UserID, req.TierCode, req.BillingCycle, country)
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

type verificationCheckoutRequest struct {
	Provider            string `json:"provider"`
	IdempotencyKey      string `json:"idempotency_key"`
	ExpectedTierVersion int64  `json:"expected_tier_version,omitempty"`
	CountryISO          string `json:"country_iso,omitempty"`
}

func (h *Handler) handleCreateVerificationCheckout(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	applicationID := strings.TrimSpace(r.PathValue("applicationId"))
	var req verificationCheckoutRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_checkout", err, sanitizer.GenericErrorMessage)
		return
	}
	if hk := strings.TrimSpace(r.Header.Get("Idempotency-Key")); hk != "" && strings.TrimSpace(req.IdempotencyKey) == "" {
		req.IdempotencyKey = hk
	}
	country := security.SanitizeText(req.CountryISO, 4, false)
	intent, err := h.ensureVerificationService().CreateCheckoutIntentReq(claims.UserID, applicationID, country, "initial", verification.CheckoutRequest{
		Provider: req.Provider, IdempotencyKey: req.IdempotencyKey,
		ExpectedTierVersion: req.ExpectedTierVersion, CountryISO: country,
	})
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, intent)
}

func (h *Handler) handleRenewVerificationCheckout(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	var req verificationCheckoutRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_renew", err, sanitizer.GenericErrorMessage)
		return
	}
	if hk := strings.TrimSpace(r.Header.Get("Idempotency-Key")); hk != "" && strings.TrimSpace(req.IdempotencyKey) == "" {
		req.IdempotencyKey = hk
	}
	country := security.SanitizeText(req.CountryISO, 4, false)
	intent, err := h.ensureVerificationService().CreateRenewCheckoutIntent(claims.UserID, country, verification.CheckoutRequest{
		Provider: req.Provider, IdempotencyKey: req.IdempotencyKey,
		ExpectedTierVersion: req.ExpectedTierVersion, CountryISO: country,
	})
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, intent)
}

func (h *Handler) handleGetVerificationIntentStatus(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	intentID := strings.TrimSpace(r.PathValue("intentId"))
	resp, err := h.ensureVerificationService().GetIntentStatus(claims.UserID, intentID)
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

type submitVerificationDocsRequest struct {
	DocType       string `json:"doc_type"`
	SelfieBase64  string `json:"selfie_base64"`
	IDFrontBase64 string `json:"id_front_base64"`
	IDBackBase64  string `json:"id_back_base64"`
}

func decodeBase64Field(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func (h *Handler) handleSubmitVerificationDocuments(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	applicationID := strings.TrimSpace(r.PathValue("applicationId"))
	var req submitVerificationDocsRequest
	// Selfie + ID images can be large; allow up to 16 MiB of base64 JSON.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024*1024)).Decode(&req); err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_docs", err, sanitizer.GenericErrorMessage)
		return
	}
	selfie, err := decodeBase64Field(req.SelfieBase64)
	if err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_selfie", err, sanitizer.GenericErrorMessage)
		return
	}
	idFront, err := decodeBase64Field(req.IDFrontBase64)
	if err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_id_front", err, sanitizer.GenericErrorMessage)
		return
	}
	idBack, err := decodeBase64Field(req.IDBackBase64)
	if err != nil {
		sanitizer.WriteSanitizedError(w, http.StatusBadRequest, "decode_verification_id_back", err, sanitizer.GenericErrorMessage)
		return
	}
	app, state, err := h.ensureVerificationService().SubmitDocuments(claims.UserID, applicationID, req.DocType, selfie, idFront, idBack)
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, verification.SubmitDocsResponse{Application: app, State: state})
}

func (h *Handler) handleCancelVerification(w http.ResponseWriter, r *http.Request) {
	claims, _, _, ok := h.requireActiveUser(w, r)
	if !ok {
		return
	}
	state, err := h.ensureVerificationService().Cancel(claims.UserID)
	if err != nil {
		writeVerificationErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}
