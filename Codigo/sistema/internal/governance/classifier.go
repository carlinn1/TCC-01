package governance

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	MaxDraftRisksPerVersion  = 3
	MaxWhatIfPerCycle        = 2
	DriftWarningThreshold    = 0.30
	CumulativeDriftThreshold = 0.20
)

// DecisionStatus represents the fail-closed server decision.
type DecisionStatus string

const (
	DecisionAllowed         DecisionStatus = "ALLOWED_CAT1"
	DecisionPendingApproval DecisionStatus = "PENDING_APPROVAL"
	DecisionRejected        DecisionStatus = "REJECTED"
	DecisionQuotaExceeded   DecisionStatus = "QUOTA_EXCEEDED"
)

// ProposalPayload is the strict JSON schema accepted from AI Agent Service (additionalProperties: false).
type ProposalPayload struct {
	ActionType    string   `json:"action_type"`
	TaskID        string   `json:"task_id,omitempty"`
	PredID        string   `json:"pred_id,omitempty"`
	SuccID        string   `json:"succ_id,omitempty"`
	RiskID        string   `json:"risk_id,omitempty"`
	IsActive      *bool    `json:"is_active,omitempty"`
	SummaryText   string   `json:"summary_text,omitempty"`
	NewTO         *float64 `json:"new_t_o,omitempty"`
	NewTM         *float64 `json:"new_t_m,omitempty"`
	NewTP         *float64 `json:"new_t_p,omitempty"`
	RiskProb      *float64 `json:"risk_prob,omitempty"`
	RiskImpact    *float64 `json:"risk_impact,omitempty"`
	RationaleText string   `json:"raw_rationale_unverified,omitempty"`
}

// EvalContext carries trusted server-side state (never supplied by the LLM — GF-05).
type EvalContext struct {
	ActiveDraftRisks  int
	WhatIfUsed        int
	CurrentTO         float64
	CurrentTM         float64
	CurrentTP         float64
	CurrentP85        float64
	HasEmpiricalEvent bool
	ReferenceMetrics  map[string]float64
}

// Decision summarizes the deterministic fail-closed classification.
type Decision struct {
	Status                    DecisionStatus
	Category                  int
	AuditEvent                string
	UnverifiedShiftWarning    bool
	RequiresDoubleConfirm     bool
	MutatesBaselineDirectly   bool
	NumericVerificationPassed bool
	Reason                    string
}

var (
	cat1Actions = map[string]bool{
		"GENERATE_STATUS_SUMMARY":    true,
		"CREATE_DRAFT_RISK":          true,
		"REQUEST_SCENARIO_SIMULATION": true,
	}
	cat2Actions = map[string]bool{
		"UPDATE_TASK_ESTIMATES":   true,
		"MODIFY_DEPENDENCY_GRAPH": true,
		"ACTIVATE_OR_MITIGATE_RISK": true,
		"UPDATE_PROJECT_BASELINE": true,
	}
	reDecimalLiteral = regexp.MustCompile(`\b\d+[.,]\d+(?:\s*%)?`)
)

// ParseStrictProposal decodes JSON rejecting unknown fields, trailing tokens, and null (GF-03).
func ParseStrictProposal(raw []byte) (ProposalPayload, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ProposalPayload{}, errors.New("empty or null proposal")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var p ProposalPayload
	if err := dec.Decode(&p); err != nil {
		return ProposalPayload{}, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ProposalPayload{}, errors.New("trailing json tokens rejected")
	}
	return p, nil
}

// ClassifyProposal enforces the static fail-closed governance table (RF08, RF09, GF-03..GF-05).
func ClassifyProposal(raw []byte, ctx EvalContext) Decision {
	p, err := ParseStrictProposal(raw)
	if err != nil {
		return rejectPolicyViolation(err.Error())
	}
	if cat1Actions[p.ActionType] {
		return evaluateCat1(p, ctx)
	}
	if cat2Actions[p.ActionType] {
		return evaluateCat2(p, ctx)
	}
	return rejectPolicyViolation("unknown action_type: " + p.ActionType)
}

func evaluateCat1(p ProposalPayload, ctx EvalContext) Decision {
	if p.ActionType == "CREATE_DRAFT_RISK" {
		if ctx.ActiveDraftRisks >= MaxDraftRisksPerVersion {
			return Decision{Status: DecisionQuotaExceeded, Category: 1, AuditEvent: "QUOTA_EXCEEDED", Reason: "draft_risks quota exceeded"}
		}
		if err := validateRiskBounds(p); err != nil {
			return rejectPolicyViolation(err.Error())
		}
	}
	if p.ActionType == "REQUEST_SCENARIO_SIMULATION" && ctx.WhatIfUsed >= MaxWhatIfPerCycle {
		return Decision{Status: DecisionQuotaExceeded, Category: 1, AuditEvent: "QUOTA_EXCEEDED", Reason: "what-if quota exceeded"}
	}
	if p.ActionType == "GENERATE_STATUS_SUMMARY" && !VerifyNumericCitations(p.SummaryText, ctx.ReferenceMetrics) {
		return rejectPolicyViolation("numeric citation mismatch against allowlist")
	}
	return Decision{Status: DecisionAllowed, Category: 1, AuditEvent: p.ActionType, NumericVerificationPassed: true}
}

func evaluateCat2(p ProposalPayload, ctx EvalContext) Decision {
	dec := Decision{
		Status:                  DecisionPendingApproval,
		Category:                2,
		AuditEvent:              "PROPOSAL_QUEUED_" + p.ActionType,
		RequiresDoubleConfirm:   p.ActionType == "UPDATE_PROJECT_BASELINE",
		MutatesBaselineDirectly: false,
	}
	if err := validateCat2Specific(p, &dec, ctx); err != nil {
		return rejectPolicyViolation(err.Error())
	}
	return dec
}

func validateCat2Specific(p ProposalPayload, dec *Decision, ctx EvalContext) error {
	switch p.ActionType {
	case "UPDATE_TASK_ESTIMATES":
		warn, err := checkSymmetricDrift(p, ctx)
		if err != nil {
			return err
		}
		dec.UnverifiedShiftWarning = warn
		if warn {
			dec.RequiresDoubleConfirm = true
		}
	case "ACTIVATE_OR_MITIGATE_RISK":
		return validateRiskMutation(p)
	case "MODIFY_DEPENDENCY_GRAPH":
		if strings.TrimSpace(p.PredID) == "" || strings.TrimSpace(p.SuccID) == "" || p.PredID == p.SuccID {
			return errors.New("invalid dependency endpoints")
		}
	}
	return nil
}

func validateRiskMutation(p ProposalPayload) error {
	hasExisting := strings.TrimSpace(p.RiskID) != ""
	hasNew := strings.TrimSpace(p.TaskID) != "" && p.RiskProb != nil && p.RiskImpact != nil
	if !hasExisting && !hasNew {
		return errors.New("risk mutation requires risk_id or (task_id, risk_prob, risk_impact)")
	}
	return validateRiskBounds(p)
}

func isOutOfRange(v, minVal, maxVal float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > maxVal
}

func validateRiskBounds(p ProposalPayload) error {
	if p.RiskProb != nil && isOutOfRange(*p.RiskProb, 0, 1) {
		return errors.New("risk_prob must be finite in [0, 1]")
	}
	if p.RiskImpact != nil && (math.IsNaN(*p.RiskImpact) || math.IsInf(*p.RiskImpact, 0) || *p.RiskImpact < 0) {
		return errors.New("risk_impact must be finite and >= 0")
	}
	return nil
}

// CheckCumulativeDrift reports whether |deltaP85| / currentP85 exceeds ±20% (GF-06).
func CheckCumulativeDrift(deltaP85, currentP85 float64) bool {
	if math.IsNaN(deltaP85) || math.IsInf(deltaP85, 0) || !isValidPositiveEstimate(currentP85) {
		return false
	}
	return math.Abs(deltaP85)/currentP85 > CumulativeDriftThreshold+1e-9
}

func isValidPositiveEstimate(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func allPositiveEstimates(vals ...float64) bool {
	for _, v := range vals {
		if !isValidPositiveEstimate(v) {
			return false
		}
	}
	return true
}

func validateDriftInputs(p ProposalPayload, ctx EvalContext) error {
	if p.NewTO == nil || p.NewTM == nil || p.NewTP == nil {
		return errors.New("missing new estimates")
	}
	if !allPositiveEstimates(ctx.CurrentTM, ctx.CurrentTP) {
		return errors.New("invalid current estimates")
	}
	if !allPositiveEstimates(*p.NewTO, *p.NewTM, *p.NewTP) {
		return errors.New("estimates must be finite and > 0")
	}
	if *p.NewTO > *p.NewTM || *p.NewTM > *p.NewTP {
		return errors.New("estimates must satisfy 0 < t_o <= t_m <= t_p")
	}
	return nil
}

func checkSymmetricDrift(p ProposalPayload, ctx EvalContext) (bool, error) {
	if err := validateDriftInputs(p, ctx); err != nil {
		return false, err
	}
	shiftM := math.Abs(*p.NewTM-ctx.CurrentTM) / ctx.CurrentTM
	shiftP := math.Abs(*p.NewTP-ctx.CurrentTP) / ctx.CurrentTP
	exceeded := shiftM > DriftWarningThreshold || shiftP > DriftWarningThreshold
	return exceeded && !ctx.HasEmpiricalEvent, nil
}

// VerifyNumericCitations checks cited decimal numbers (PT-BR/EN, optional %) against reference metrics (fail-closed, RNF09).
func VerifyNumericCitations(text string, refs map[string]float64) bool {
	matches := reDecimalLiteral.FindAllString(text, -1)
	if len(matches) == 0 {
		return true
	}
	if len(refs) == 0 {
		return false
	}
	for _, raw := range matches {
		if !matchesAnyReference(raw, refs) {
			return false
		}
	}
	return true
}

func parseCitationValue(raw string) (float64, float64, bool, bool) {
	trimmed := strings.TrimSpace(raw)
	isPct := strings.HasSuffix(trimmed, "%")
	normalized := strings.Replace(strings.TrimSpace(strings.TrimSuffix(trimmed, "%")), ",", ".", 1)
	val, err := strconv.ParseFloat(normalized, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, 0, false, false
	}
	tol := 0.05
	if parts := strings.Split(normalized, "."); len(parts) == 2 && len(parts[1]) >= 2 {
		tol = 0.01
	}
	return val, tol, isPct, true
}

func matchesAnyReference(raw string, refs map[string]float64) bool {
	val, tol, isPct, ok := parseCitationValue(raw)
	if !ok {
		return false
	}
	for _, ref := range refs {
		if math.IsNaN(ref) || math.IsInf(ref, 0) {
			continue
		}
		target := ref
		if isPct && ref >= 0 && ref <= 1 {
			target = ref * 100.0
		}
		if math.Abs(val-target) <= tol+1e-9 {
			return true
		}
	}
	return false
}

func rejectPolicyViolation(reason string) Decision {
	return Decision{
		Status:                  DecisionRejected,
		Category:                0,
		AuditEvent:              "SECURITY_POLICY_VIOLATION",
		MutatesBaselineDirectly: false,
		Reason:                  reason,
	}
}
