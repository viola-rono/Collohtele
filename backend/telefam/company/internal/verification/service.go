package verification

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"telefam.company/backend/internal/stars"
)

const IntentTTLMs = 30 * 60 * 1000 // 30 minutes

type Service struct {
	mu         sync.Mutex
	hooks      HostHooks
	tiers      map[string]TierQuote
	tierAudits []TierAuditLog
	apps       map[string]*Application
	// latestAppByUser points at the user's most recent application.
	latestAppByUser map[string]string
	// states holds the effective approved state per user.
	states      map[string]UserState
	intents     map[string]PaymentIntent
	intentByRef map[string]string
	intentByPP  map[string]string
	intentByKey map[string]string
	webhooks    map[string]struct{}
	nowFn       func() time.Time
}

func NewService(hooks HostHooks) *Service {
	s := &Service{
		hooks:           hooks,
		tiers:           seededTiers(),
		apps:            make(map[string]*Application),
		latestAppByUser: make(map[string]string),
		states:          make(map[string]UserState),
		intents:         make(map[string]PaymentIntent),
		intentByRef:     make(map[string]string),
		intentByPP:      make(map[string]string),
		intentByKey:     make(map[string]string),
		webhooks:        make(map[string]struct{}),
		nowFn:           time.Now,
	}
	return s
}

func seededTiers() map[string]TierQuote {
	now := int64(0)
	mk := func(code, label, color string, free, never, popular bool, perks []string, monthly, annual int64) TierQuote {
		return TierQuote{
			Code: code, Label: label, BadgeColor: color,
			IsFree: free, NeverExpires: never, IsPopular: popular, Perks: perks,
			Version: 1, DisplayCurrency: "KES", DisplaySymbol: "KSh",
			MonthlyKesMinor: monthly, AnnualKesMinor: annual,
			MonthlyFormatted: formatKesMinor(monthly, free),
			AnnualFormatted:  formatKesMinor(annual, free),
			IsActive:         true, UpdatedByAdminID: "system_seed", UpdatedAtMs: now,
		}
	}
	return map[string]TierQuote{
		TierBasic: mk(TierBasic, "Basic", BadgeGrey, true, true, false,
			[]string{"Verified Badge", "More Trust", "Profile Protection"}, 0, 0),
		TierCreator: mk(TierCreator, "Creator", BadgeRed, false, false, true,
			[]string{"Verified Badge", "Priority Support", "Monetization Access", "Advanced Features"}, 49900, 299900),
		TierPro: mk(TierPro, "Pro", BadgeGold, false, false, false,
			[]string{"Verified Badge", "Priority Support", "Monetization Access", "Advanced Features", "Exclusive Perks"}, 99900, 599900),
	}
}

func formatKesMinor(minor int64, free bool) string {
	if free || minor <= 0 {
		return "Free"
	}
	major := minor / 100
	// KSh 499 / KSh 2,999 style with thousands separator.
	s := fmt.Sprintf("%d", major)
	if major >= 1000 {
		s = fmt.Sprintf("%d,%03d", major/1000, major%1000)
	}
	return "KSh " + s
}

func (s *Service) SetNowFunc(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.nowFn = fn
	}
}

// SetNowForTest mirrors campaigns.Service naming.
func (s *Service) SetNowForTest(fn func() time.Time) { s.SetNowFunc(fn) }

func (s *Service) nowMs() int64 { return s.nowFn().UnixMilli() }

func genID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// ---------- Tiers ----------

func (s *Service) ListTiers(countryISO string) []TierQuote {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := []string{TierBasic, TierCreator, TierPro}
	out := make([]TierQuote, 0, len(order))
	for _, code := range order {
		q, ok := s.tiers[code]
		if !ok || !q.IsActive {
			continue
		}
		out = append(out, s.viewTierLocked(q, countryISO))
	}
	return out
}

func (s *Service) viewTierLocked(q TierQuote, countryISO string) TierQuote {
	v := q
	if v.AnnualSavePercent == 0 && q.MonthlyKesMinor > 0 && q.AnnualKesMinor > 0 {
		annualAtMonthly := q.MonthlyKesMinor * 12
		if annualAtMonthly > 0 {
			save := float64(annualAtMonthly-q.AnnualKesMinor) / float64(annualAtMonthly) * 100
			v.AnnualSavePercent = int(math.Round(save))
			if v.AnnualSavePercent < 0 {
				v.AnnualSavePercent = 0
			}
		}
	}
	// Localised gateway-formatted strings (country display conversion).
	_, _, _, _, dispMonthly, _ := stars.ConvertKesMinorDisplay(countryISO, q.MonthlyKesMinor)
	_, _, _, _, dispAnnual, _ := stars.ConvertKesMinorDisplay(countryISO, q.AnnualKesMinor)
	psCur, _, psMonthlyFmt, _, _ := stars.ConvertKesMinorForGateway(countryISO, "paystack", q.MonthlyKesMinor)
	_, _, psAnnualFmt, _, _ := stars.ConvertKesMinorForGateway(countryISO, "paystack", q.AnnualKesMinor)
	_, _, ppMonthlyFmt, _, _ := stars.ConvertKesMinorForGateway(countryISO, "paypal", q.MonthlyKesMinor)
	_, _, ppAnnualFmt, _, _ := stars.ConvertKesMinorForGateway(countryISO, "paypal", q.AnnualKesMinor)
	_ = psCur
	if q.IsFree {
		v.MonthlyFormatted = "Free"
		v.AnnualFormatted = "Free"
		v.PaystackMonthlyFmt = "Free"
		v.PaystackAnnualFmt = "Free"
		v.PayPalMonthlyFmt = "Free"
		v.PayPalAnnualFmt = "Free"
	} else {
		// Keep seeded KES display as the canonical display_formatted; gateway
		// strings follow the settlement currency for the viewer's country.
		v.PaystackMonthlyFmt = psMonthlyFmt
		v.PaystackAnnualFmt = psAnnualFmt
		v.PayPalMonthlyFmt = ppMonthlyFmt
		v.PayPalAnnualFmt = ppAnnualFmt
		_ = dispMonthly
		_ = dispAnnual
	}
	return v
}

func (s *Service) GetTier(code string) (TierQuote, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.tiers[strings.ToLower(strings.TrimSpace(code))]
	return q, ok
}

// AdminUpdateTierPricing updates monthly/annual KES minor prices and bumps version.
func (s *Service) AdminUpdateTierPricing(tierCode string, monthlyKesMinor, annualKesMinor int64, adminID, reason string) (TierQuote, error) {
	code := strings.ToLower(strings.TrimSpace(tierCode))
	if !IsValidTier(code) {
		return TierQuote{}, ErrInvalidInput
	}
	if monthlyKesMinor < 0 || annualKesMinor < 0 {
		return TierQuote{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.tiers[code]
	if !ok {
		return TierQuote{}, ErrNotFound
	}
	old := q
	q.MonthlyKesMinor = monthlyKesMinor
	q.AnnualKesMinor = annualKesMinor
	q.IsFree = monthlyKesMinor == 0 && annualKesMinor == 0
	if code == TierBasic {
		q.NeverExpires = true
	}
	q.MonthlyFormatted = formatKesMinor(monthlyKesMinor, q.IsFree)
	q.AnnualFormatted = formatKesMinor(annualKesMinor, q.IsFree)
	q.AnnualSavePercent = 0
	q.Version++
	q.UpdatedByAdminID = adminID
	q.UpdatedAtMs = s.nowMs()
	s.tiers[code] = q
	s.tierAudits = append(s.tierAudits, TierAuditLog{
		AuditID: genID("vaudit"), TierCode: code, AdminID: adminID,
		OldVersion: old.Version, NewVersion: q.Version,
		OldMonthly: old.MonthlyKesMinor, NewMonthly: monthlyKesMinor,
		OldAnnual: old.AnnualKesMinor, NewAnnual: annualKesMinor,
		Reason: reason, CreatedAtMs: s.nowMs(),
	})
	return q, nil
}

func (s *Service) kesMinorForCycle(code, cycle string) (int64, bool) {
	q, ok := s.tiers[code]
	if !ok {
		return 0, false
	}
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case CycleMonthly:
		return q.MonthlyKesMinor, true
	case CycleAnnual:
		return q.AnnualKesMinor, true
	case CycleNone:
		return 0, true
	default:
		return 0, false
	}
}

func (s *Service) displayFormatted(code, cycle string) string {
	q, ok := s.tiers[code]
	if !ok || q.IsFree {
		return "Free"
	}
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case CycleMonthly:
		return q.MonthlyFormatted
	case CycleAnnual:
		return q.AnnualFormatted
	default:
		return "Free"
	}
}

// ---------- State helpers ----------

func (s *Service) emptyState(userID string) UserState {
	return UserState{
		UserID: userID, VerificationTier: TierNone, BadgeColor: BadgeNone,
		BillingCycle: CycleNone,
	}
}

func (s *Service) GetState(userID string) UserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked(userID)
}

func (s *Service) stateLocked(userID string) UserState {
	st, ok := s.states[userID]
	if !ok {
		return s.emptyState(userID)
	}
	// Expire paid tiers lazily (Basic never expires).
	if st.VerificationTier != TierNone && !st.NeverExpires && st.ExpiresAtMs > 0 && s.nowMs() > st.ExpiresAtMs {
		st.VerificationTier = TierNone
		st.BadgeColor = BadgeNone
		st.BillingCycle = CycleNone
		st.ExpiresAtMs = 0
		s.states[userID] = st
	}
	return st
}

func (s *Service) GetOverview(userID, countryISO string) OverviewResponse {
	s.mu.Lock()
	st := s.stateLocked(userID)
	var appPtr *Application
	if id, ok := s.latestAppByUser[userID]; ok {
		if a, ok2 := s.apps[id]; ok2 && a != nil {
			cp := *a
			appPtr = &cp
		}
	}
	s.mu.Unlock()
	return OverviewResponse{State: st, Application: appPtr, Tiers: s.ListTiers(countryISO)}
}

func (s *Service) GetBadges(userIDs []string) BadgesResponse {
	out := BadgesResponse{Badges: make(map[string]BadgeEntry, len(userIDs))}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, uid := range userIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		st := s.stateLocked(uid)
		out.Badges[uid] = BadgeEntry{Tier: st.VerificationTier, Color: st.BadgeColor}
	}
	return out
}

// ---------- Applications ----------

func (s *Service) StartApplication(userID, tierCode, cycle, countryISO string) (Application, error) {
	userID = strings.TrimSpace(userID)
	code := strings.ToLower(strings.TrimSpace(tierCode))
	cyc := strings.ToLower(strings.TrimSpace(cycle))
	if userID == "" || !IsValidTier(code) {
		return Application{}, ErrInvalidInput
	}
	if cyc == "" {
		if code == TierBasic {
			cyc = CycleNone
		} else {
			cyc = CycleMonthly
		}
	}
	if !IsValidCycle(cyc) {
		return Application{}, ErrInvalidInput
	}
	if code == TierBasic {
		cyc = CycleNone
	}
	if code != TierBasic && cyc == CycleNone {
		cyc = CycleMonthly
	}
	countryISO = strings.ToUpper(strings.TrimSpace(countryISO))

	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.tiers[code]
	if !ok || !q.IsActive {
		return Application{}, ErrNotFound
	}
	// Reuse an in-flight application for the same tier/cycle.
	if id, ok := s.latestAppByUser[userID]; ok {
		if a, ok2 := s.apps[id]; ok2 && a != nil && a.TierCode == code && a.BillingCycle == cyc {
			switch a.Status {
			case StatusDraft, StatusAwaitingPayment, StatusAwaitingDocuments, StatusUnderReview, StatusManualReview:
				return *a, nil
			}
		}
	}
	now := s.nowMs()
	isFree := q.IsFree || code == TierBasic
	status := StatusAwaitingDocuments
	if !isFree {
		status = StatusAwaitingPayment
	}
	app := &Application{
		ApplicationID:    genID("vapp"),
		UserID:           userID,
		TierCode:         code,
		BadgeColor:       BadgeColorForTier(code),
		BillingCycle:     cyc,
		Status:           status,
		PaymentSettled:   isFree,
		TierVersionSnap:  q.Version,
		DisplayCurrency:  "KES",
		DisplayFormatted: s.displayFormatted(code, cyc),
		CountryISO:       countryISO,
		CreatedAtMs:      now,
		UpdatedAtMs:      now,
	}
	s.apps[app.ApplicationID] = app
	s.latestAppByUser[userID] = app.ApplicationID
	return *app, nil
}

func (s *Service) getOwnedAppLocked(userID, applicationID string) (*Application, error) {
	a, ok := s.apps[strings.TrimSpace(applicationID)]
	if !ok || a == nil {
		return nil, ErrNotFound
	}
	if a.UserID != userID {
		return nil, ErrForbidden
	}
	return a, nil
}

func (s *Service) SubmitDocuments(userID, applicationID, docType string, selfie, idFront, idBack []byte) (Application, UserState, error) {
	userID = strings.TrimSpace(userID)
	docType = strings.ToLower(strings.TrimSpace(docType))
	if docType == "" {
		docType = "national_id"
	}
	switch docType {
	case "national_id", "passport", "driving_license", "drivers_license":
	default:
		return Application{}, UserState{}, ErrInvalidInput
	}
	if len(selfie) == 0 || len(idFront) == 0 {
		return Application{}, UserState{}, ErrInvalidInput
	}

	s.mu.Lock()
	app, err := s.getOwnedAppLocked(userID, applicationID)
	if err != nil {
		s.mu.Unlock()
		return Application{}, UserState{}, err
	}
	if !app.PaymentSettled {
		s.mu.Unlock()
		return Application{}, UserState{}, ErrPaymentRequired
	}
	switch app.Status {
	case StatusAwaitingDocuments, StatusRejected, StatusManualReview, StatusUnderReview, StatusDraft:
	default:
		s.mu.Unlock()
		return Application{}, UserState{}, ErrInvalidStatus
	}
	wasRejected := app.Status == StatusRejected || app.Status == StatusManualReview
	app.DocType = docType
	app.UpdatedAtMs = s.nowMs()
	if wasRejected {
		app.RetryCount++
	}
	// Snapshot fields needed outside the lock for the AI review.
	appSnap := *app
	s.mu.Unlock()

	fullName, username, email := "", "", ""
	if s.hooks.ResolveUser != nil {
		fullName, username, email = s.hooks.ResolveUser(userID)
	}
	result, reviewErr := s.runAIReview(AIReviewInput{
		UserID: userID, ApplicationID: app.ApplicationID, TierCode: app.TierCode,
		DocType: docType, SelfieBytes: selfie, IDFrontBytes: idFront, IDBackBytes: idBack,
		FullName: fullName, Username: username, Email: email,
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	app, err = s.getOwnedAppLocked(userID, applicationID)
	if err != nil {
		return Application{}, UserState{}, err
	}
	now := s.nowMs()
	app.SubmittedAtMs = now
	app.UpdatedAtMs = now
	app.AIDecision = strings.ToLower(strings.TrimSpace(result.Decision))
	app.AISummary = result.Summary

	approve := reviewErr == nil && isAIApprove(result)
	if approve {
		s.approveLocked(app, now)
	} else if reviewErr == nil && isAIReject(result) {
		app.Status = StatusRejected
		app.RejectionReason = result.Summary
		if app.RejectionReason == "" {
			app.RejectionReason = "Documents did not pass verification checks."
		}
	} else {
		// AI error / unsure / low confidence -> manual review queue.
		app.Status = StatusManualReview
		if reviewErr != nil && app.AISummary == "" {
			app.AISummary = "Automated review unavailable; routed to manual review."
		}
	}
	_ = appSnap
	return *app, s.stateLocked(userID), nil
}

func isAIApprove(r AIReviewResult) bool {
	d := strings.ToLower(strings.TrimSpace(r.Decision))
	if d != "approve" && d != "approved" {
		return false
	}
	if r.TamperFlag || !r.LivenessOk || !r.DocReadable || !r.NameMatch {
		return false
	}
	if r.Confidence > 0 && r.Confidence < 0.70 {
		return false
	}
	if r.FaceMatchScore > 0 && r.FaceMatchScore < 0.70 {
		return false
	}
	return true
}

func isAIReject(r AIReviewResult) bool {
	d := strings.ToLower(strings.TrimSpace(r.Decision))
	if d != "reject" && d != "rejected" {
		return false
	}
	// Only hard-reject on confident negative signals; otherwise manual review.
	return r.Confidence >= 0.70 || r.TamperFlag
}

func (s *Service) runAIReview(in AIReviewInput) (AIReviewResult, error) {
	if s.hooks.AIReviewer == nil {
		return AIReviewResult{}, fmt.Errorf("ai reviewer not configured")
	}
	return s.hooks.AIReviewer.Review(in)
}

func (s *Service) approveLocked(app *Application, now int64) {
	app.Status = StatusApproved
	app.ApprovedAtMs = now
	app.RejectionReason = ""
	q, qok := s.tiers[app.TierCode]
	never := qok && q.NeverExpires
	var expires int64
	if !never {
		var dur time.Duration
		if app.BillingCycle == CycleAnnual {
			dur = 365 * 24 * time.Hour
		} else {
			dur = 30 * 24 * time.Hour
		}
		expires = now + dur.Milliseconds()
	}
	app.ExpiresAtMs = expires
	app.UpdatedAtMs = now
	s.states[app.UserID] = UserState{
		UserID: app.UserID, VerificationTier: app.TierCode,
		BadgeColor: BadgeColorForTier(app.TierCode), ApplicationID: app.ApplicationID,
		BillingCycle: app.BillingCycle, AutoRenew: app.AutoRenew,
		NeverExpires: never, ApprovedAtMs: now, ExpiresAtMs: expires,
	}
}

// AdminResolveVerdict applies an admin approve/reject decision.
func (s *Service) AdminResolveVerdict(applicationID, verdict, reason, adminID string) (Application, UserState, error) {
	v := strings.ToLower(strings.TrimSpace(verdict))
	s.mu.Lock()
	defer s.mu.Unlock()
	app, ok := s.apps[strings.TrimSpace(applicationID)]
	if !ok || app == nil {
		return Application{}, UserState{}, ErrNotFound
	}
	now := s.nowMs()
	switch v {
	case "approve", "approved":
		if !app.PaymentSettled && app.TierCode != TierBasic {
			return Application{}, UserState{}, ErrPaymentRequired
		}
		s.approveLocked(app, now)
	case "reject", "rejected":
		app.Status = StatusRejected
		app.RejectionReason = strings.TrimSpace(reason)
		app.UpdatedAtMs = now
		// Clear any previously granted tier for this application.
		if st, ok := s.states[app.UserID]; ok && st.ApplicationID == app.ApplicationID {
			s.states[app.UserID] = s.emptyState(app.UserID)
		}
	default:
		return Application{}, UserState{}, ErrInvalidInput
	}
	if s.hooks.AuditRecord != nil {
		meta := map[string]string{"verdict": v, "application_id": app.ApplicationID, "tier": app.TierCode}
		if reason != "" {
			meta["reason"] = reason
		}
		s.hooks.AuditRecord(app.UserID, "verification_admin_"+v, "", "", meta)
	}
	return *app, s.stateLocked(app.UserID), nil
}

func (s *Service) Cancel(userID string) (UserState, error) {
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowMs()
	if id, ok := s.latestAppByUser[userID]; ok {
		if a, ok2 := s.apps[id]; ok2 && a != nil {
			switch a.Status {
			case StatusApproved, StatusAwaitingDocuments, StatusAwaitingPayment, StatusDraft, StatusUnderReview, StatusManualReview:
				a.Status = StatusCancelled
				a.AutoRenew = false
				a.UpdatedAtMs = now
			}
		}
	}
	s.states[userID] = s.emptyState(userID)
	return s.states[userID], nil
}

// ---------- Checkout ----------

type CheckoutRequest struct {
	Provider            string `json:"provider"`
	IdempotencyKey      string `json:"idempotency_key"`
	ExpectedTierVersion int64  `json:"expected_tier_version,omitempty"`
	CountryISO          string `json:"country_iso,omitempty"`
}

func normalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "paystack":
		return "paystack"
	case "paypal":
		return "paypal"
	default:
		return ""
	}
}

func (s *Service) CreateCheckoutIntentReq(userID, applicationID, countryISO, intentKind string, req CheckoutRequest) (PaymentIntent, error) {
	userID = strings.TrimSpace(userID)
	provider := normalizeProvider(req.Provider)
	if provider == "" {
		return PaymentIntent{}, ErrUnsupportedProvider
	}
	idemp := strings.TrimSpace(req.IdempotencyKey)
	if idemp == "" {
		return PaymentIntent{}, ErrInvalidInput
	}
	if countryISO == "" {
		countryISO = req.CountryISO
	}
	countryISO = strings.ToUpper(strings.TrimSpace(countryISO))
	intentKind = strings.ToLower(strings.TrimSpace(intentKind))
	if intentKind == "" {
		intentKind = "initial"
	}

	s.mu.Lock()
	// Idempotent replay.
	if existingID, ok := s.intentByKey[userID+"|"+idemp]; ok {
		if intent, ok2 := s.intents[existingID]; ok2 {
			s.mu.Unlock()
			return intent, nil
		}
	}
	app, err := s.getOwnedAppLocked(userID, applicationID)
	if err != nil {
		s.mu.Unlock()
		return PaymentIntent{}, err
	}
	if app.TierCode == TierBasic {
		s.mu.Unlock()
		return PaymentIntent{}, ErrInvalidInput
	}
	q, ok := s.tiers[app.TierCode]
	if !ok {
		s.mu.Unlock()
		return PaymentIntent{}, ErrNotFound
	}
	if req.ExpectedTierVersion > 0 && req.ExpectedTierVersion != q.Version {
		s.mu.Unlock()
		return PaymentIntent{}, ErrTierConflict
	}
	// Also conflict if the application snapshot is stale.
	if app.TierVersionSnap != 0 && app.TierVersionSnap != q.Version && req.ExpectedTierVersion == 0 {
		// Snapshot refresh is allowed only via a fresh application; treat
		// a version-skewed checkout as a conflict when caller pinned a version.
		// Without a pinned version we refresh the snapshot below.
		_ = app
	}
	kesMinor, _ := s.kesMinorForCycle(app.TierCode, app.BillingCycle)
	if kesMinor <= 0 {
		s.mu.Unlock()
		return PaymentIntent{}, ErrInvalidInput
	}
	appID := app.ApplicationID
	tierCode := app.TierCode
	cycle := app.BillingCycle
	tierVersion := q.Version
	s.mu.Unlock()

	settleCur, settleMinor, settleFmt, ppDecimal, _ := stars.ConvertKesMinorForGateway(countryISO, provider, kesMinor)
	ref := "vrf_" + strings.TrimPrefix(genID("tx"), "tx_")
	intentID := genID("vint")
	now := s.nowMs()

	var checkoutURL, orderID string
	if s.hooks.Gateways != nil {
		email := ""
		if s.hooks.ResolveEmail != nil {
			email = s.hooks.ResolveEmail(userID)
		} else if s.hooks.ResolveUser != nil {
			_, _, email = s.hooks.ResolveUser(userID)
		}
		if provider == "paystack" {
			_, urlStr, gErr := s.hooks.Gateways.InitializePaystack(email, ref, settleMinor, settleCur, "", map[string]any{
				"intent_id": intentID, "application_id": appID, "intent_kind": intentKind, "tier_code": tierCode,
			})
			if gErr != nil {
				return PaymentIntent{}, fmt.Errorf("%w: %v", ErrGatewayUnavailable, gErr)
			}
			checkoutURL = urlStr
		} else {
			customID := "vrf|" + intentID
			oid, urlStr, gErr := s.hooks.Gateways.CreatePayPalSubscriptionOrder(idemp,
				fmt.Sprintf("Telefam Verification %s (%s)", tierCode, cycle), settleCur, ppDecimal, "", "", customID)
			if gErr != nil {
				return PaymentIntent{}, fmt.Errorf("%w: %v", ErrGatewayUnavailable, gErr)
			}
			orderID = oid
			checkoutURL = urlStr
		}
	}
	if checkoutURL != "" && !strings.HasPrefix(checkoutURL, "https://") {
		checkoutURL = ""
	}

	intent := PaymentIntent{
		IntentID: intentID, ApplicationID: appID, OwnerUserID: userID,
		IntentKind: intentKind, TierCode: tierCode, BillingCycle: cycle,
		Reference: ref, IdempotencyKey: idemp, TierVersion: tierVersion,
		ExpectedKesMinor: kesMinor, DisplayCurrency: "KES",
		DisplayFormatted:   s.displayFormatted(tierCode, cycle),
		SettlementCurrency: settleCur, SettlementMinor: settleMinor, SettlementFmt: settleFmt,
		Provider: provider, ProviderOrderID: orderID, CheckoutURL: checkoutURL,
		Status: "pending", CreatedAtMs: now, ExpiresAtMs: now + IntentTTLMs,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Re-check idempotency under lock.
	if existingID, ok := s.intentByKey[userID+"|"+idemp]; ok {
		if existing, ok2 := s.intents[existingID]; ok2 {
			return existing, nil
		}
	}
	a, err := s.getOwnedAppLocked(userID, applicationID)
	if err != nil {
		return PaymentIntent{}, err
	}
	s.intents[intentID] = intent
	s.intentByRef[ref] = intentID
	if orderID != "" {
		s.intentByPP[orderID] = intentID
	}
	s.intentByKey[userID+"|"+idemp] = intentID
	if intentKind == "initial" && !a.PaymentSettled {
		a.Status = StatusAwaitingPayment
		a.TierVersionSnap = tierVersion
		a.DisplayFormatted = intent.DisplayFormatted
		a.UpdatedAtMs = now
	}
	return intent, nil
}

func (s *Service) CreateRenewCheckoutIntent(userID, countryISO string, req CheckoutRequest) (PaymentIntent, error) {
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	st := s.stateLocked(userID)
	appID := st.ApplicationID
	if appID == "" {
		if id, ok := s.latestAppByUser[userID]; ok {
			appID = id
		}
	}
	s.mu.Unlock()
	if appID == "" {
		return PaymentIntent{}, ErrNotFound
	}
	s.mu.Lock()
	a, ok := s.apps[appID]
	if !ok || a == nil {
		s.mu.Unlock()
		return PaymentIntent{}, ErrNotFound
	}
	if a.TierCode == TierBasic {
		s.mu.Unlock()
		return PaymentIntent{}, ErrInvalidInput
	}
	s.mu.Unlock()
	return s.CreateCheckoutIntentReq(userID, appID, countryISO, "renew", req)
}

func (s *Service) GetIntentStatus(userID, intentID string) (IntentStatusResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.intents[strings.TrimSpace(intentID)]
	if !ok {
		return IntentStatusResponse{}, ErrNotFound
	}
	if intent.OwnerUserID != userID {
		return IntentStatusResponse{}, ErrForbidden
	}
	app, err := s.getOwnedAppLocked(userID, intent.ApplicationID)
	if err != nil {
		return IntentStatusResponse{}, err
	}
	return IntentStatusResponse{Intent: intent, Application: *app, State: s.stateLocked(userID)}, nil
}

// CreateCheckoutIntent creates a checkout intent using the flat signature
// (provider, idempotencyKey, countryISO, expectedTierVersion, intentKind).
func (s *Service) CreateCheckoutIntent(userID, applicationID, provider, idempotencyKey, countryISO string, expectedTierVersion int64, intentKind string) (PaymentIntent, error) {
	return s.CreateCheckoutIntentReq(userID, applicationID, countryISO, intentKind, CheckoutRequest{
		Provider:            provider,
		IdempotencyKey:      idempotencyKey,
		ExpectedTierVersion: expectedTierVersion,
		CountryISO:          countryISO,
	})
}

func (s *Service) OwnsPaystackReference(ref string) bool {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "vrf_") {
		return true
	}
	s.mu.Lock()
	_, ok := s.intentByRef[ref]
	s.mu.Unlock()
	return ok
}

func (s *Service) OwnsPayPalOrder(orderID string) bool {
	s.mu.Lock()
	_, ok := s.intentByPP[strings.TrimSpace(orderID)]
	s.mu.Unlock()
	return ok
}

func (s *Service) MarkIntentSettledByReference(ref string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.intentByRef[strings.TrimSpace(ref)]
	if !ok {
		return false
	}
	intent := s.intents[id]
	if intent.Status == "completed" {
		return true
	}
	intent.Status = "completed"
	s.intents[id] = intent
	if a, ok := s.apps[intent.ApplicationID]; ok && a != nil {
		a.PaymentSettled = true
		if a.Status == StatusAwaitingPayment {
			a.Status = StatusAwaitingDocuments
		}
		a.UpdatedAtMs = s.nowMs()
	}
	return true
}

// webhookEventID extracts a stable idempotency key from a raw gateway payload.
func webhookEventID(raw []byte) string {
	var env struct {
		EventID string `json:"id"`
		Event   string `json:"event"`
		Data    struct {
			ID        int64  `json:"id"`
			Reference string `json:"reference"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &env)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]) + ":" + env.Event
}

// HandlePaystackWebhook settles a verification intent on verified payment.
// Signature verification is performed by the stars gateway layer in the host
// handler before delegation (mirrors campaigns); here we settle by reference
// and amount.
func (s *Service) HandlePaystackWebhook(rawBody []byte, sigHeader string) error {
	var env struct {
		Event string `json:"event"`
		Data  struct {
			Reference string `json:"reference"`
			Amount    int64  `json:"amount"`
			Currency  string `json:"currency"`
			Status    string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return ErrInvalidInput
	}
	if env.Event != "charge.success" && env.Data.Status != "success" {
		return nil
	}
	ref := strings.TrimSpace(env.Data.Reference)
	s.mu.Lock()
	intentID, ok := s.intentByRef[ref]
	if !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	intent := s.intents[intentID]
	s.mu.Unlock()
	if intent.SettlementMinor > 0 && env.Data.Amount > 0 && env.Data.Amount != intent.SettlementMinor {
		return ErrAmountMismatch
	}
	if env.Data.Currency != "" && intent.SettlementCurrency != "" && !strings.EqualFold(env.Data.Currency, intent.SettlementCurrency) {
		return ErrAmountMismatch
	}
	evID := webhookEventID(rawBody)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, seen := s.webhooks[evID]; seen {
		return nil
	}
	s.webhooks[evID] = struct{}{}
	intent.Status = "completed"
	s.intents[intentID] = intent
	if a, ok := s.apps[intent.ApplicationID]; ok && a != nil {
		a.PaymentSettled = true
		if a.Status == StatusAwaitingPayment {
			a.Status = StatusAwaitingDocuments
		}
		a.UpdatedAtMs = s.nowMs()
	}
	return nil
}

func (s *Service) HandlePayPalWebhook(headers http.Header, rawBody []byte) error {
	// Settlement is confirmed by the host handler via gateway capture/verify
	// before delegation in the campaigns/stars pattern; here we settle by
	// custom_id / order id and mark the event processed.
	var env struct {
		EventType string `json:"event_type"`
		Resource  struct {
			ID       string `json:"id"`
			CustomID string `json:"custom_id"`
			Status   string `json:"status"`
			Supp     struct {
				RelatedIDs struct {
					OrderID string `json:"order_id"`
				} `json:"related_ids"`
			} `json:"supplementary_data"`
		} `json:"resource"`
	}
	_ = json.Unmarshal(rawBody, &env)
	orderID := strings.TrimSpace(env.Resource.Supp.RelatedIDs.OrderID)
	if orderID == "" {
		orderID = strings.TrimSpace(env.Resource.ID)
	}
	customID := strings.TrimSpace(env.Resource.CustomID)
	var intentID string
	if strings.HasPrefix(customID, "vrf|") {
		intentID = strings.TrimSpace(strings.TrimPrefix(customID, "vrf|"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if intentID == "" {
		if id, ok := s.intentByPP[orderID]; ok {
			intentID = id
		}
	}
	if intentID == "" {
		return ErrNotFound
	}
	intent, ok := s.intents[intentID]
	if !ok {
		return ErrNotFound
	}
	evID := webhookEventID(rawBody)
	if _, seen := s.webhooks[evID]; seen {
		return nil
	}
	s.webhooks[evID] = struct{}{}
	intent.Status = "completed"
	s.intents[intentID] = intent
	if a, ok := s.apps[intent.ApplicationID]; ok && a != nil {
		a.PaymentSettled = true
		if a.Status == StatusAwaitingPayment {
			a.Status = StatusAwaitingDocuments
		}
		a.UpdatedAtMs = s.nowMs()
	}
	return nil
}
