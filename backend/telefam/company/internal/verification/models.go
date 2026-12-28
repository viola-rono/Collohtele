package verification

import (
	"errors"
	"strings"
)

var (
	ErrNotFound            = errors.New("not found")
	ErrForbidden           = errors.New("forbidden")
	ErrInvalidInput        = errors.New("invalid verification input")
	ErrTierConflict        = errors.New("verification tier price changed; please review updated quote")
	ErrInvalidStatus       = errors.New("invalid application status for this action")
	ErrPaymentRequired     = errors.New("payment required before submitting documents")
	ErrUnsupportedProvider = errors.New("unsupported payment provider")
	ErrGatewayUnavailable  = errors.New("payment gateway unavailable")
	ErrAmountMismatch      = errors.New("payment amount or currency mismatch")
	ErrInvalidSignature    = errors.New("invalid webhook signature")
)

// Tier codes (API values).
const (
	TierNone    = "none"
	TierBasic   = "basic"
	TierCreator = "creator"
	TierPro     = "pro"
)

// Billing cycles.
const (
	CycleNone    = "none"
	CycleMonthly = "monthly"
	CycleAnnual  = "annual"
)

// Application statuses.
const (
	StatusNone              = "none"
	StatusDraft             = "draft"
	StatusAwaitingPayment   = "awaiting_payment"
	StatusAwaitingDocuments = "awaiting_documents"
	StatusUnderReview       = "under_review"
	StatusManualReview      = "manual_review"
	StatusApproved          = "approved"
	StatusRejected          = "rejected"
	StatusExpired           = "expired"
	StatusCancelled         = "cancelled"
)

// Badge colors.
const (
	BadgeNone = "none"
	BadgeGrey = "grey"
	BadgeRed  = "red"
	BadgeGold = "gold"
)

func BadgeColorForTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case TierBasic:
		return BadgeGrey
	case TierCreator:
		return BadgeRed
	case TierPro:
		return BadgeGold
	default:
		return BadgeNone
	}
}

func IsValidTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case TierBasic, TierCreator, TierPro:
		return true
	default:
		return false
	}
}

func IsValidCycle(cycle string) bool {
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case CycleNone, CycleMonthly, CycleAnnual:
		return true
	default:
		return false
	}
}

// TierQuote is the admin-controlled, versioned price quote for a tier.
type TierQuote struct {
	Code               string   `json:"code"`
	Label              string   `json:"label"`
	BadgeColor         string   `json:"badge_color"`
	IsFree             bool     `json:"is_free"`
	NeverExpires       bool     `json:"never_expires"`
	IsPopular          bool     `json:"is_popular"`
	Perks              []string `json:"perks"`
	Version            int64    `json:"version"`
	DisplayCurrency    string   `json:"display_currency"`
	DisplaySymbol      string   `json:"display_symbol"`
	MonthlyKesMinor    int64    `json:"monthly_kes_minor"`
	AnnualKesMinor     int64    `json:"annual_kes_minor"`
	MonthlyFormatted   string   `json:"monthly_formatted"`
	AnnualFormatted    string   `json:"annual_formatted"`
	AnnualSavePercent  int      `json:"annual_save_percent"`
	PaystackMonthlyFmt string   `json:"paystack_monthly_formatted"`
	PaystackAnnualFmt  string   `json:"paystack_annual_formatted"`
	PayPalMonthlyFmt   string   `json:"paypal_monthly_formatted"`
	PayPalAnnualFmt    string   `json:"paypal_annual_formatted"`
	IsActive           bool     `json:"is_active"`
	UpdatedByAdminID   string   `json:"-"`
	UpdatedAtMs        int64    `json:"-"`
}

type TierAuditLog struct {
	AuditID     string `json:"audit_id"`
	TierCode    string `json:"tier_code"`
	AdminID     string `json:"admin_id"`
	OldVersion  int64  `json:"old_version"`
	NewVersion  int64  `json:"new_version"`
	OldMonthly  int64  `json:"old_monthly_kes_minor"`
	NewMonthly  int64  `json:"new_monthly_kes_minor"`
	OldAnnual   int64  `json:"old_annual_kes_minor"`
	NewAnnual   int64  `json:"new_annual_kes_minor"`
	Reason      string `json:"reason"`
	CreatedAtMs int64  `json:"created_at_ms"`
}

// UserState is the effective verification state for a user.
type UserState struct {
	UserID           string `json:"user_id"`
	VerificationTier string `json:"verification_tier"`
	BadgeColor       string `json:"badge_color"`
	ApplicationID    string `json:"application_id"`
	BillingCycle     string `json:"billing_cycle"`
	AutoRenew        bool   `json:"auto_renew"`
	NeverExpires     bool   `json:"never_expires"`
	ApprovedAtMs     int64  `json:"approved_at_ms"`
	ExpiresAtMs      int64  `json:"expires_at_ms"`
}

// Application is a single verification application.
type Application struct {
	ApplicationID    string `json:"application_id"`
	UserID           string `json:"user_id"`
	TierCode         string `json:"tier_code"`
	BadgeColor       string `json:"badge_color"`
	BillingCycle     string `json:"billing_cycle"`
	Status           string `json:"status"`
	PaymentSettled   bool   `json:"payment_settled"`
	TierVersionSnap  int64  `json:"tier_version_snap"`
	DisplayCurrency  string `json:"display_currency"`
	DisplayFormatted string `json:"display_formatted"`
	DocType          string `json:"doc_type"`
	AIDecision       string `json:"ai_decision"`
	AISummary        string `json:"ai_summary"`
	RejectionReason  string `json:"rejection_reason"`
	RetryCount       int    `json:"retry_count"`
	AutoRenew        bool   `json:"auto_renew"`
	CountryISO       string `json:"country_iso,omitempty"`
	SubmittedAtMs    int64  `json:"submitted_at_ms"`
	ApprovedAtMs     int64  `json:"approved_at_ms"`
	ExpiresAtMs      int64  `json:"expires_at_ms"`
	CreatedAtMs      int64  `json:"created_at_ms"`
	UpdatedAtMs      int64  `json:"updated_at_ms"`
}

// PaymentIntent mirrors the mobile VerificationPaymentIntentDto.
type PaymentIntent struct {
	IntentID           string `json:"intent_id"`
	ApplicationID      string `json:"application_id"`
	OwnerUserID        string `json:"owner_user_id,omitempty"`
	IntentKind         string `json:"intent_kind"`
	TierCode           string `json:"tier_code"`
	BillingCycle       string `json:"billing_cycle"`
	Reference          string `json:"reference"`
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
	TierVersion        int64  `json:"tier_version,omitempty"`
	ExpectedKesMinor   int64  `json:"expected_kes_minor,omitempty"`
	DisplayCurrency    string `json:"display_currency,omitempty"`
	DisplayFormatted   string `json:"display_formatted"`
	SettlementCurrency string `json:"settlement_currency"`
	SettlementMinor    int64  `json:"settlement_minor,omitempty"`
	SettlementFmt      string `json:"settlement_formatted"`
	Provider           string `json:"provider"`
	ProviderOrderID    string `json:"provider_order_id,omitempty"`
	CheckoutURL        string `json:"checkout_url"`
	Status             string `json:"status"`
	CreatedAtMs        int64  `json:"created_at_ms,omitempty"`
	ExpiresAtMs        int64  `json:"expires_at_ms,omitempty"`
}

type OverviewResponse struct {
	State       UserState    `json:"state"`
	Application *Application `json:"application"`
	Tiers       []TierQuote  `json:"tiers"`
}

type IntentStatusResponse struct {
	Intent      PaymentIntent `json:"intent"`
	Application Application   `json:"application"`
	State       UserState     `json:"state"`
}

type SubmitDocsResponse struct {
	Application Application `json:"application"`
	State       UserState   `json:"state"`
}

type BadgeEntry struct {
	Tier  string `json:"tier"`
	Color string `json:"color"`
}

type BadgesResponse struct {
	Badges map[string]BadgeEntry `json:"badges"`
}

// AI review contract. HostHooks.AIReviewer implements Reviewer.
type AIReviewInput struct {
	UserID        string
	ApplicationID string
	TierCode      string
	DocType       string
	SelfieBytes   []byte
	IDFrontBytes  []byte
	IDBackBytes   []byte
	FullName      string
	Username      string
	Email         string
}

type AIReviewResult struct {
	Decision       string  `json:"decision"` // approve | reject | unsure
	Confidence     float64 `json:"confidence"`
	FaceMatchScore float64 `json:"face_match_score"`
	LivenessOk     bool    `json:"liveness_ok"`
	DocReadable    bool    `json:"doc_readable"`
	NameMatch      bool    `json:"name_match"`
	TamperFlag     bool    `json:"tamper_flag"`
	Summary        string  `json:"summary"`
	ReviewerTag    string  `json:"reviewer_tag"`
}

type AIReviewer interface {
	Review(input AIReviewInput) (AIReviewResult, error)
}

// HostHooks wires the service to the host Handler (profiles, gateways, audit).
type HostHooks struct {
	ResolveUser  func(userID string) (fullName, username, email string)
	ResolveEmail func(userID string) string
	AIReviewer   AIReviewer
	AuditRecord  func(userID, event, deviceFP, ipFP string, meta map[string]string)
	NotifyUser   func(userID, title, body, refID string)
	PublicBase   string
	Gateways     GatewayClient
}

// GatewayClient is the subset of stars.PaymentGateways used for checkout.
// *stars.PaymentGateways satisfies it directly.
type GatewayClient interface {
	InitializePaystack(email, reference string, amountMinor int64, currency, callbackURL string, metadata map[string]any) (string, string, error)
	CreatePayPalSubscriptionOrder(idempotencyKey, description, currency, valueDecimal, returnURL, cancelURL, customID string) (string, string, error)
}
